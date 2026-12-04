package server

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// web.go 是浏览器入口。桌面 UI（desktop/frontend/dist）不改动——这里只做
// 两件事：目录存在时原样托管静态文件；不存在时给一个极简内置页（token
// 输入 + whoami 自检），保证裸跑 meterd 时浏览器里不至于只有 404。

var webCandidates = []string{
	"desktop/frontend/dist",
	"frontend/dist",
	"web/dist",
}

func findWebRoot() string {
	if v := os.Getenv("METER_WEB"); v != "" {
		if st, err := os.Stat(v); err == nil && st.IsDir() {
			return v
		}
	}
	for _, c := range webCandidates {
		if st, err := os.Stat(c); err == nil && st.IsDir() {
			return c
		}
	}
	return ""
}

func (s *Server) handleWeb(w http.ResponseWriter, r *http.Request) {
	root := findWebRoot()
	if root != "" {
		name := strings.TrimPrefix(r.URL.Path, "/")
		if name == "" {
			name = "index.html"
		}
		p := filepath.Join(root, filepath.Clean("/"+name))
		// Clean 后 p 仍在 root 下；防 /.. 之类越权。
		if !strings.HasPrefix(p, root) {
			http.NotFound(w, r)
			return
		}
		if data, err := os.ReadFile(p); err == nil {
			w.Header().Set("Content-Type", contentTypeOf(name))
			_, _ = w.Write(data)
			return
		}
		// SPA 兜底：未知路径回 index.html。
		if data, err := os.ReadFile(filepath.Join(root, "index.html")); err == nil {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(data)
			return
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(serverHTML))
}

func contentTypeOf(name string) string {
	switch {
	case strings.HasSuffix(name, ".html"):
		return "text/html; charset=utf-8"
	case strings.HasSuffix(name, ".js"):
		return "text/javascript; charset=utf-8"
	case strings.HasSuffix(name, ".css"):
		return "text/css; charset=utf-8"
	case strings.HasSuffix(name, ".svg"):
		return "image/svg+xml"
	case strings.HasSuffix(name, ".png"):
		return "image/png"
	case strings.HasSuffix(name, ".json"):
		return "application/json; charset=utf-8"
	}
	return "application/octet-stream"
}

// serverHTML 是没有静态目录时的备用控制台。token 只放 sessionStorage
// （标签页一关就没了，浏览器持久化里不留凭据）；URL 的 #token=… 由入队
// 命令生成的一次性链接自动填充后立刻从地址栏抹掉。
const serverHTML = `<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>Meter · 团队成本治理</title>
<style>
:root{color-scheme:dark}
body{font:14px/1.6 ui-sans-serif,system-ui,sans-serif;background:#101014;color:#e6e6ea;margin:0;display:flex;min-height:100vh;align-items:center;justify-content:center}
.card{width:min(560px,92vw);background:#17171d;border:1px solid #2a2a33;border-radius:12px;padding:28px}
h1{font-size:17px;margin:0 0 4px}
p.sub{color:#9a9aa6;margin:0 0 18px;font-size:13px}
input{width:100%;box-sizing:border-box;background:#101014;border:1px solid #33333d;border-radius:8px;color:#e6e6ea;padding:10px 12px;font:13px ui-monospace,monospace}
button{margin-top:12px;width:100%;background:#4f6ef7;border:0;border-radius:8px;color:#fff;padding:10px;font-weight:600;cursor:pointer}
pre{background:#101014;border:1px solid #2a2a33;border-radius:8px;padding:12px;font-size:12px;overflow:auto;max-height:320px;white-space:pre-wrap;word-break:break-all}
.err{color:#ff7b7b}
a{color:#8fa6ff}
</style></head><body><div class="card">
<h1>Meter 服务端</h1>
<p class="sub">桌面 UI 不变；这里是裸跑 meterd 时的备用自检页。token 只存 sessionStorage。</p>
<div id="gate"><input id="tok" placeholder="mtr_…（管理员 token 见 data 目录 admin-token 文件）">
<button onclick="go()">登录</button></div>
<pre id="out" hidden></pre>
<p class="sub" style="margin-top:16px">API：<a href="/api/v1/meta">/api/v1/meta</a> · 完整端点见 docs/TEAM-GOVERNANCE.md</p>
</div>
<script>
const out=document.getElementById('out');
const tokInput=document.getElementById('tok');
// 一次性链接自动填充：读完立刻从地址栏抹掉，避免被复制 / 进历史。
if(location.hash.startsWith('#token=')){
  tokInput.value=decodeURIComponent(location.hash.slice(7));
  history.replaceState(null,'',location.pathname+location.search);
}
if(sessionStorage.getItem('meter_token'))tokInput.value=sessionStorage.getItem('meter_token');
async function go(){
  out.hidden=false;out.className='';
  const t=tokInput.value.trim();
  try{
    const r=await fetch('/api/v1/whoami',{headers:{Authorization:'Bearer '+t}});
    const j=await r.json();
    if(!r.ok){out.textContent='HTTP '+r.status+' '+JSON.stringify(j);out.className='err';return}
    sessionStorage.setItem('meter_token',t);
    out.textContent=JSON.stringify(j,null,2);
  }catch(e){out.textContent=String(e);out.className='err'}
}
</script></body></html>`
