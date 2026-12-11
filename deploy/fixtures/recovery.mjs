// 容器验收夹具。由 deploy/test_container.py 在专属 Docker 项目内调用，依赖 Node 24。
// seed 在已停机的临时实例中写入合成凭据和发布项；serve 仅在该项目网络模拟只读 Kubernetes API。
// 参数为 seed 或 serve 及测试项目名。目录标记或测试账号不符时中止。
import { createCipheriv, randomBytes } from 'node:crypto';
import { readFileSync } from 'node:fs';
import { createServer } from 'node:https';
import { DatabaseSync } from 'node:sqlite';

const [, , action, project] = process.argv;
if (!/^ka-dlv-[a-f0-9]{12}$/.test(project) || readFileSync('/fixture-id', 'utf8') !== project) {
  throw Error('需要本次临时验收项目标记');
}
const token = `test-${project}`;
const uid = '806c944e-3073-46c9-a587-21c19f390d6d';

function seed() {
  const db = new DatabaseSync('/data/kubeatlas.db');
  const user = db.prepare("SELECT id FROM accounts WHERE username='dlv-admin' AND is_admin=1").get();
  const group = db.prepare("SELECT id FROM user_groups WHERE name='dlv-ops'").get();
  if (!user || !group || db.prepare('SELECT count(*) AS n FROM clusters').get().n !== 0) {
    throw Error('需要本次初始化的空白测试实例');
  }
  const key = Buffer.from(readFileSync('/private/master.key', 'utf8').trim(), 'base64');
  const now = BigInt(Date.now()) * 1000000n;
  const put = db.prepare('INSERT INTO vault_records(purpose,record_id,key_version,sealed,expires_at_ns) VALUES(?,?,1,?,?)');
  function protect(purpose, id, value, expiry) {
    const nonce = randomBytes(12);
    const cipher = createCipheriv('aes-256-gcm', key, nonce);
    cipher.setAAD(Buffer.from(`kubeatlas/vault/${purpose}/${id}/1/${expiry ?? 0}`));
    const body = Buffer.concat([nonce, cipher.update(JSON.stringify(value)), cipher.final(), cipher.getAuthTag()]);
    put.run(purpose, id, body, expiry);
  }
  try {
    db.exec('PRAGMA foreign_keys=ON; BEGIN IMMEDIATE');
    db.prepare('INSERT INTO group_members VALUES(?,?)').run(group.id, user.id);
    db.prepare(`INSERT INTO clusters(id,name,endpoint,status,version,metrics_version,message,checked_at,revision,cluster_uid,credential_version)
      VALUES(11,'fixture','https://dlv-api:9443','connected','','','','',2,?,1)`).run(uid);
    db.prepare("INSERT INTO group_scopes VALUES(21,?,11,'orders',1),(22,?,11,'former',0)").run(group.id,group.id);
    protect('cluster_credential', 11, {token, ca:readFileSync('/private/tls.crt','utf8')}, null);
    db.prepare("INSERT INTO release_batches VALUES(1,?,'fixture-request',zeroblob(32),?)").run(user.id,now);
    db.exec("INSERT INTO release_targets VALUES(1,11,'orders')");
    for (const [ordinal, status] of ['pending','sending','uncertain','submitted'].entries()) {
      const id = ordinal + 1, name = `config-${id}`;
      db.prepare(`INSERT INTO release_items(id,batch_id,cluster_id,ordinal,api_version,kind,name,namespace,mode,status,marker,history,next_check_ns)
        VALUES(?,1,11,?,'v1','ConfigMap',?,'orders','apply',?,?,x'7b7d',?)`).run(id,ordinal,name,status,`marker-${name}`,id < 4 ? now : null);
      if (id < 4) {
        const manifest = {apiVersion:'v1',kind:'ConfigMap',metadata:{name,namespace:'orders'}};
        protect('temporary_manifest', id, {ClusterID:11, Namespace:'orders', APIVersion:'v1', Kind:'ConfigMap', Name:name, Mode:'apply', Manifest:manifest},
          id === 3 ? now - 1000000000n : now + 3600000000000n);
      }
    }
    db.exec('COMMIT');
  } finally {
    key.fill(0);
    db.close();
  }
}

function serve() {
  createServer({cert:readFileSync('/tls/tls.crt'),key:readFileSync('/tls/tls.key')}, (req,res) => {
    const path = new URL(req.url,'https://dlv-api').pathname;
    const valid = req.headers.authorization === `Bearer ${token}`;
    console.log(`${req.method} ${path} ${valid ? 'authorized' : 'denied'}`);
    let code = 404, body = {kind:'Status',apiVersion:'v1',status:'Failure',reason:'NotFound',code:404};
    if (!valid || req.method !== 'GET') {
      code = 403;
    } else if (path === '/api/v1/namespaces/kube-system') {
      code = 200;
      body = {apiVersion:'v1',kind:'Namespace',metadata:{name:'kube-system',uid}};
    } else if (path === '/api/v1') {
      code = 200;
      body = {apiVersion:'v1',kind:'APIResourceList',groupVersion:'v1',
        resources:[{name:'configmaps',kind:'ConfigMap',namespaced:true,verbs:['get','create','patch']}]};
    }
    res.writeHead(code, {'Content-Type':'application/json'});
    res.end(JSON.stringify(body));
  }).listen(9443);
}

if (action === 'seed') seed();
else if (action === 'serve') serve();
else throw Error('未知测试操作');
