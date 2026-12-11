package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/util/validation"
)

const (
	sensitiveLogBytes      = 256 << 10
	sensitiveLogChunk      = 16 << 10
	sensitiveLogLines      = 500
	sensitiveLogLifetime   = 30 * time.Second
	sensitiveLogPerCluster = 2
	sensitiveLogTotal      = 8
)

// 保留集群连接池的余量供身份、Pod UID 和其他巡检读取使用。空闲集群不占名额。
var sensitiveLogSlots = struct {
	sync.Mutex
	total    int
	clusters map[*clusterClient]int
}{clusters: make(map[*clusterClient]int)}

func takeLogSlot(client *clusterClient) (func(), error) {
	sensitiveLogSlots.Lock()
	defer sensitiveLogSlots.Unlock()
	if sensitiveLogSlots.total >= sensitiveLogTotal || sensitiveLogSlots.clusters[client] >= sensitiveLogPerCluster {
		return nil, &authProblem{429, "日志读取已达并发上限，请在现有读取结束后重试"}
	}
	sensitiveLogSlots.total++
	sensitiveLogSlots.clusters[client]++
	return func() {
		sensitiveLogSlots.Lock()
		defer sensitiveLogSlots.Unlock()
		sensitiveLogSlots.total--
		sensitiveLogSlots.clusters[client]--
		if sensitiveLogSlots.clusters[client] == 0 {
			delete(sensitiveLogSlots.clusters, client)
		}
	}, nil
}

type logSelection struct {
	uid, container   string
	previous, follow bool
}

func parseLogSelection(raw string) (logSelection, error) {
	q, err := url.ParseQuery(raw)
	if err != nil {
		return logSelection{}, badBody
	}
	for key, values := range q {
		if len(values) != 1 {
			return logSelection{}, badBody
		}
		switch key {
		case "uid", "container":
		case "previous", "follow":
			if values[0] != "true" && values[0] != "false" {
				return logSelection{}, badBody
			}
		default:
			return logSelection{}, badBody
		}
	}
	selection := logSelection{q.Get("uid"), q.Get("container"), q.Get("previous") == "true", q.Get("follow") == "true"}
	if selection.uid == "" || len(selection.uid) > 128 || len(validation.IsDNS1123Label(selection.container)) != 0 ||
		selection.previous && selection.follow {
		return logSelection{}, badBody
	}
	return selection, nil
}

type logContainer struct {
	Name string `json:"name"`
}

type logContainerStatus struct {
	Name         string `json:"name"`
	RestartCount int    `json:"restartCount"`
	LastState    struct {
		Terminated *struct{} `json:"terminated"`
	} `json:"lastState"`
}

type logPod struct {
	sensitiveObject
	Spec struct {
		Containers          []logContainer `json:"containers"`
		InitContainers      []logContainer `json:"initContainers"`
		EphemeralContainers []logContainer `json:"ephemeralContainers"`
	} `json:"spec"`
	Status struct {
		ContainerStatuses          []logContainerStatus `json:"containerStatuses"`
		InitContainerStatuses      []logContainerStatus `json:"initContainerStatuses"`
		EphemeralContainerStatuses []logContainerStatus `json:"ephemeralContainerStatuses"`
	} `json:"status"`
}

var logPodReplaced = &authProblem{409, "Pod 实例已删除或同名重建，请重新选择 Pod"}

func (r *sensitiveRead) verifyPod(sel logSelection, checkPrevious bool) error {
	var pod logPod
	if err := r.getObject("pods", &pod); err != nil {
		if err == sensitiveAbsent {
			return logPodReplaced
		}
		return err
	}
	if !r.matches(pod.sensitiveObject, "Pod") {
		return sensitiveInvalid
	}
	if pod.Metadata.UID != sel.uid {
		return logPodReplaced
	}
	spec := pod.Spec
	found := false
	for _, group := range [][]logContainer{spec.Containers, spec.InitContainers, spec.EphemeralContainers} {
		if slices.Contains(group, logContainer{sel.container}) {
			found = true
			break
		}
	}
	if !found {
		return &authProblem{404, "该 Pod 实例中没有选定的容器"}
	}
	if !checkPrevious || !sel.previous {
		return nil
	}
	st := pod.Status
	for _, group := range [][]logContainerStatus{st.ContainerStatuses, st.InitContainerStatuses, st.EphemeralContainerStatuses} {
		for _, status := range group {
			if status.Name != sel.container {
				continue
			}
			if status.RestartCount > 0 || status.LastState.Terminated != nil {
				return nil
			}
			return &authProblem{409, "该容器尚无重启记录，没有上一次运行日志"}
		}
	}
	return &authProblem{409, "集群尚未报告此容器的运行状态，无法定位上一次实例"}
}

type sensitiveLogFrame struct {
	Type   string `json:"type"`
	Data   []byte `json:"data,omitempty"`
	Reason string `json:"reason,omitempty"`
}

func (s *inspection) podLogs(w http.ResponseWriter, req *http.Request) {
	sensitiveHeaders(w)
	if req.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		authError(w, &authProblem{405, "请使用 GET 读取日志"})
		return
	}
	sel, err := parseLogSelection(req.URL.RawQuery)
	if err != nil {
		authError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(req.Context(), sensitiveLogLifetime)
	defer cancel()
	r, err := s.startSensitive(ctx, req, cookieToken(req, sessionCookie))
	if err != nil {
		authError(w, err)
		return
	}
	defer r.close()
	release, err := takeLogSlot(r.client)
	if err != nil {
		authError(w, err)
		return
	}
	defer release()
	if err := r.streamLogs(w, sel); err != nil {
		authError(w, r.problem(err))
	}
}

func (r *sensitiveRead) streamLogs(w http.ResponseWriter, sel logSelection) error {
	if err := r.verifyPod(sel, true); err != nil {
		return err
	}
	query := url.Values{"container": {sel.container}, "previous": {strconv.FormatBool(sel.previous)},
		"follow": {strconv.FormatBool(sel.follow)}, "tailLines": {strconv.Itoa(sensitiveLogLines)},
		"limitBytes": {strconv.Itoa(sensitiveLogBytes)}}
	// apiserver 会先协商 API 响应格式，再转发 kubelet 的 text/plain 日志流。
	resp, err := r.get(r.ctx, r.objectPath("pods")+"/log?"+query.Encode(), "text/plain, "+clusterJSON)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	// pods/log 无 UID 前置条件。上游按名称绑定实例后再次核验，首个字节和后续每一块都受保护。
	if err := r.verifyPod(sel, false); err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		if sel.previous && (resp.StatusCode == 400 || resp.StatusCode == 404 || resp.StatusCode == 410) {
			return &authProblem{410, "集群已无法提供上一次实例日志，可能已轮转或实例记录已清理"}
		}
		if resp.StatusCode == http.StatusBadRequest {
			return &authProblem{409, "当前容器日志尚不可用，请核对容器运行状态"}
		}
		return sensitiveStatus(resp.StatusCode)
	}
	typ, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if typ != "text/plain" {
		return sensitiveInvalid
	}
	enc := json.NewEncoder(w)
	started := false
	err = r.deliver(w, "", func() error {
		started = true
		w.Header().Set("Content-Type", "application/x-ndjson")
		return enc.Encode(sensitiveLogFrame{Type: "open"})
	})
	if err != nil {
		if started {
			return nil
		}
		return err
	}
	reason := r.forwardLogs(w, resp.Body, enc, sel)
	// 终止帧只含固定原因。即使上游静默、撤权或中断，浏览器也能清除旧显示。
	ctrl := http.NewResponseController(w)
	_ = ctrl.SetWriteDeadline(time.Now().Add(sensitiveWriteTime))
	defer ctrl.SetWriteDeadline(time.Time{})
	if enc.Encode(sensitiveLogFrame{Type: "end", Reason: reason}) == nil {
		_ = ctrl.Flush()
	}
	return nil
}

func (r *sensitiveRead) forwardLogs(w http.ResponseWriter, body io.Reader, enc *json.Encoder, sel logSelection) string {
	buf := make([]byte, sensitiveLogChunk)
	defer clear(buf)
	remaining := sensitiveLogBytes
	for remaining > 0 {
		n, readErr := body.Read(buf[:min(len(buf), remaining)])
		if err := context.Cause(r.ctx); err != nil {
			return r.logStopReason(err)
		}
		if n > 0 {
			if err := r.verifyPod(sel, false); err != nil {
				return r.logStopReason(err)
			}
			if err := r.deliver(w, "", func() error {
				return enc.Encode(sensitiveLogFrame{Type: "data", Data: buf[:n]})
			}); err != nil {
				return r.logStopReason(err)
			}
			remaining -= n
		}
		if remaining == 0 || readErr == io.EOF {
			if err := r.checkAccess(); err != nil {
				return r.logStopReason(err)
			}
			if remaining == 0 {
				return "size_limit"
			}
			return "eof"
		}
		if readErr != nil {
			return "disconnected"
		}
	}
	return "size_limit"
}

func (r *sensitiveRead) logStopReason(err error) string {
	// 并发撤权可能先让 SQL/TLS 返回 context.Canceled，保留最初触发关闭的授权原因。
	if cause := context.Cause(r.ctx); cause != nil {
		err = cause
	}
	var p *authProblem
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "time_limit"
	case errors.Is(err, logPodReplaced):
		return "pod_changed"
	case errors.As(err, &p) && p.status == 401:
		return "session_expired"
	case errors.As(err, &p) && (p.status == 403 || p.status == 404):
		return "access_changed"
	default:
		return "disconnected"
	}
}
