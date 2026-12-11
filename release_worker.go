package main

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"sync"
	"time"

	kjson "k8s.io/apimachinery/pkg/util/json"
)

// 找出就绪的项。后写在同一服务内按集群串行，其余集群可独立取得进展。
const readyReleaseItem = `i.next_check_ns IS NOT NULL AND i.next_check_ns<=?
 AND NOT EXISTS (SELECT 1 FROM release_dependencies d JOIN release_items p ON p.id=d.prerequisite_id
 WHERE d.item_id=i.id AND p.status IN ('pending','sending'))`

func (s *releaseService) run(ctx context.Context) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	completed := make(chan int64, 4)
	active := map[int64]bool{}
	var workers sync.WaitGroup
	defer workers.Wait()
	var lastCleanup time.Time
	for ctx.Err() == nil {
		if time.Since(lastCleanup) >= time.Hour {
			if err := s.prune(ctx, time.Now()); err != nil && ctx.Err() == nil {
				log.Print("发布历史清理失败")
			}
			lastCleanup = time.Now()
		}
		if len(active) < cap(completed) {
			rows, err := s.auth.db.QueryContext(ctx, `SELECT i.cluster_id FROM release_items i WHERE `+readyReleaseItem+` GROUP BY i.cluster_id ORDER BY min(i.next_check_ns),min(i.id)`, time.Now().UnixNano())
			if err == nil {
				var clusters []int64
				for rows.Next() && len(active)+len(clusters) < cap(completed) {
					var cluster int64
					if err = rows.Scan(&cluster); err != nil {
						break
					}
					if !active[cluster] {
						clusters = append(clusters, cluster)
					}
				}
				if err == nil {
					err = rows.Err()
				}
				rows.Close()
				for _, cluster := range clusters {
					active[cluster] = true
					workers.Go(func() {
						err := s.processNext(ctx, cluster)
						if err != nil && ctx.Err() == nil {
							log.Print("发布队列暂不可用，稍后重新核对")
							waitInspection(ctx, 2*time.Second)
						}
						select {
						case completed <- cluster:
						case <-ctx.Done():
						}
					})
				}
			}
			if err != nil && ctx.Err() == nil {
				log.Print("无法读取发布队列")
			}
		}
		select {
		case <-ctx.Done():
			return
		case id := <-completed:
			delete(active, id)
		case <-ticker.C:
		case <-s.wake:
		}
	}
}

func (s *releaseService) prune(ctx context.Context, now time.Time) error {
	if s.retention <= 0 {
		return nil
	}
	// 级联删除目标、历史正文、依赖和回执。保留请求标识与摘要，防止很晚到达的网络重试再次写入集群。
	_, err := s.auth.db.ExecContext(ctx, `DELETE FROM release_targets WHERE batch_id IN
		(SELECT b.id FROM release_batches b WHERE b.created_at_ns<? AND NOT EXISTS
		(SELECT 1 FROM release_items i WHERE i.batch_id=b.id AND i.next_check_ns IS NOT NULL))`, now.Add(-s.retention).UnixNano())
	return err
}

func (s *releaseService) processNext(ctx context.Context, clusterID int64) error {
	var id, actor int64
	var namespace, status, marker, priorUID string
	err := s.auth.db.QueryRowContext(ctx, `SELECT i.id,b.actor_id,i.namespace,i.status,i.marker,i.prior_uid FROM release_items i
		JOIN release_batches b ON b.id=i.batch_id WHERE i.cluster_id=? AND `+readyReleaseItem+` ORDER BY i.next_check_ns,i.id LIMIT 1`,
		clusterID, time.Now().UnixNano()).Scan(&id, &actor, &namespace, &status, &marker, &priorUID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	// 该锁不用 SQLite 事务跨越网络请求。撤权若已提交，下方查询直接跳过派发。
	s.auth.releaseDispatch.RLock()
	defer s.auth.releaseDispatch.RUnlock()
	allowed, err := releaseAllowed(ctx, s.auth.db, actor, clusterID, namespace)
	if err != nil {
		return err
	}
	alreadySent := status == "sending" || status == "uncertain"
	if !allowed && !alreadySent {
		return s.finishItem(ctx, id, actor, "denied", "无权发布", releaseReceipt{}, false)
	}
	data, err := s.vault.get(ctx, s.auth.db, temporaryManifest, id)
	if errors.Is(err, sql.ErrNoRows) {
		if alreadySent {
			return s.finishItem(ctx, id, actor, "uncertain", "执行清单已到期，现有证据无法确认写入结果", releaseReceipt{}, false)
		}
		return s.finishItem(ctx, id, actor, "failed", "执行清单已到期，尚未派发", releaseReceipt{}, false)
	}
	if err != nil {
		return err
	}
	var item releaseItem
	err = kjson.Unmarshal(data, &item)
	clear(data)
	if err != nil || item.ClusterID != clusterID || item.Namespace != namespace {
		return errors.New("发布执行内容无效")
	}
	item.PriorUID = priorUID
	if !allowed {
		return s.finishItem(ctx, id, actor, "uncertain", "当前已无核对权限，已发送请求的结果待核实", releaseReceipt{}, true)
	}
	opCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	if !alreadySent {
		var blocked bool
		err = s.auth.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM release_dependencies d JOIN release_items p ON p.id=d.prerequisite_id
			WHERE d.item_id=? AND p.status<>'submitted')`, id).Scan(&blocked)
		if err != nil {
			return err
		}
		if blocked {
			return s.finishItem(ctx, id, actor, "failed", "引用的资源未成功提交，本项未派发", releaseReceipt{}, false)
		}
	}
	client, err := s.target(opCtx, clusterID)
	if err != nil {
		if alreadySent {
			return s.finishItem(ctx, id, actor, "uncertain", "暂时无法连接目标集群核对已发送的请求", releaseReceipt{}, true)
		}
		return s.finishItem(ctx, id, actor, "failed", err.Error(), releaseReceipt{}, false)
	}
	var receipt releaseReceipt
	if alreadySent {
		receipt, err = reconcileRelease(opCtx, client, item, marker)
		if err != nil {
			return s.finishItem(ctx, id, actor, "uncertain", "现有对象无法证实本次变更，结果待核实", releaseReceipt{}, true)
		}
	} else {
		switch {
		case item.Rollback != nil:
			item.PriorUID = item.Rollback.UID
		case item.Mode != "create":
			item.PriorUID, err = releaseObjectIdentity(opCtx, client, item)
			if err != nil && !errors.Is(err, errClusterAbsent) && !errors.Is(err, errClusterDenied) {
				return s.finishItem(ctx, id, actor, "failed", "无法核对目标对象的身份，本项尚未派发", releaseReceipt{}, false)
			}
		}
		if _, err = s.auth.db.ExecContext(ctx, `UPDATE release_items SET status='sending',prior_uid=? WHERE id=? AND status='pending'`, item.PriorUID, id); err != nil {
			return err
		}
		receipt, err = writeRelease(opCtx, client, item, marker)
		if errors.Is(err, errReleaseUncertain) {
			// 立刻进行一次只读核对。仍有歧义时由后台延迟复核，不重复请求写入。
			receipt, err = reconcileRelease(opCtx, client, item, marker)
			if err != nil {
				return s.finishItem(ctx, id, actor, "uncertain", "未取得确定回执，结果待核实", releaseReceipt{}, true)
			}
		}
		if err != nil {
			return s.finishItem(ctx, id, actor, "failed", err.Error(), releaseReceipt{}, false)
		}
	}
	return s.finishItem(ctx, id, actor, "submitted", "", receipt, false)
}

func (s *releaseService) finishItem(ctx context.Context, id, actor int64, status, reason string, receipt releaseReceipt, recheck bool) error {
	tx, err := s.auth.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var due any
	if recheck {
		due = time.Now().Add(30 * time.Second).UnixNano()
	} else if err = deleteTerminalManifest(ctx, tx, id); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE release_items SET status=?,reason=?,uid=?,resource_version=?,generation=?,template_hash=?,next_check_ns=? WHERE id=?`,
		status, reason, receipt.UID, receipt.ResourceVersion, receipt.Generation, receipt.TemplateHash, due, id)
	if err != nil {
		return err
	}
	if !recheck {
		outcome := "denied"
		if status == "submitted" {
			outcome = "success"
		}
		if err = recordAudit(ctx, tx, actor, "release_dispatch", id, outcome); err != nil {
			return err
		}
	}
	return tx.Commit()
}
