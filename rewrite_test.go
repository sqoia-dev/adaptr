package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRewriteHTMLBodyRewritesAbsoluteAttrs(t *testing.T) {
	basePath = "/myapp"
	startupInjection = `<base href="/myapp/">` + `<script>window.__adaptrBaseInject=true;</script>` + rewriteScriptFor(basePath)

	in := []byte(`<!doctype html><html><head><title>x</title></head><body>
<script src="/assets/main.js"></script>
<link href="/assets/style.css" rel="stylesheet">
<form action="/submit"></form>
<img src="//cdn.example.com/x.png">
<img data-src="/keep-me.png">
</body></html>`)

	out := string(rewriteHTMLBody(in))
	if !strings.Contains(out, `src="./assets/main.js"`) {
		t.Fatalf("expected rewritten script src, got %s", out)
	}
	if !strings.Contains(out, `href="./assets/style.css"`) {
		t.Fatalf("expected rewritten stylesheet href, got %s", out)
	}
	if !strings.Contains(out, `action="./submit"`) {
		t.Fatalf("expected rewritten form action, got %s", out)
	}
	if !strings.Contains(out, `src="//cdn.example.com/x.png"`) {
		t.Fatalf("protocol-relative URL should be left alone, got %s", out)
	}
	if !strings.Contains(out, `data-src="/keep-me.png"`) {
		t.Fatalf("compound attributes should not be rewritten, got %s", out)
	}
	if !strings.Contains(out, `<base href="/myapp/">`) {
		t.Fatalf("expected base href injection, got %s", out)
	}
	if !strings.Contains(out, `var b='/myapp'`) {
		t.Fatalf("expected configured base path baked into interceptor, got %s", out)
	}
}

func TestRewriteHTMLBodyFindsHeadAfterLongPreamble(t *testing.T) {
	basePath = ""
	startupInjection = rewriteScriptFor("")
	preamble := strings.Repeat("<!-- pad -->", 80)
	in := []byte(preamble + `<html><head lang="en"><title>x</title></head><body></body></html>`)
	out := string(rewriteHTMLBody(in))
	if !strings.Contains(out, `<head lang="en">`+startupInjection) {
		t.Fatalf("expected injection after head even with a long preamble")
	}
}

func TestRewriteCSS(t *testing.T) {
	in := []byte(`
body { background: url(/img/bg.png); }
.a { background: url("/img/a.png"); }
.b { background: url('/img/b.png'); }
.c { background: url(//cdn.example.com/c.png); }
@import "/theme.css";
@import '/other.css';
/*# sourceMappingURL=/assets/app.css.map */
`)
	out := string(rewriteCSS(in))
	for _, want := range []string{
		`url(./img/bg.png)`,
		`url("./img/a.png")`,
		`url('./img/b.png')`,
		`url(//cdn.example.com/c.png)`,
		`@import "./theme.css"`,
		`@import './other.css'`,
		`sourceMappingURL=./assets/app.css.map`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %s", want, out)
		}
	}
}

func TestRewriteJSViteAndWebpack(t *testing.T) {
	vite := []byte(`const assetsURL=function(e){return"/"+e}; const x="/assets/chunk.js"; const y="/logo.svg"; const api="/api/v1/auth";`)
	out := string(rewriteJS(vite))
	if !strings.Contains(out, `new URL(dep,importerUrl||location.href).href`) {
		t.Fatalf("vite assetsURL was not rewritten: %s", out)
	}
	if !strings.Contains(out, `"./assets/chunk.js"`) {
		t.Fatalf("vite /assets path was not rewritten: %s", out)
	}
	if !strings.Contains(out, `"./logo.svg"`) {
		t.Fatalf("root svg was not rewritten: %s", out)
	}
	if !strings.Contains(out, `"/api/v1/auth"`) {
		t.Fatalf("API path should be left for the runtime interceptor: %s", out)
	}

	webpack := []byte(`__webpack_require__.p="/"; window.location.replace("/workspace/x"); //# sourceMappingURL=/assets/app.js.map`)
	out = string(rewriteJS(webpack))
	if !strings.Contains(out, `__webpack_require__.p="./"`) {
		t.Fatalf("webpack public path was not rewritten: %s", out)
	}
	if !strings.Contains(out, `window.__wlr("/workspace/x")`) {
		t.Fatalf("location.replace call site was not rewritten: %s", out)
	}
	if !strings.Contains(out, `sourceMappingURL=./assets/app.js.map`) {
		t.Fatalf("js sourcemap URL was not rewritten: %s", out)
	}

	next := []byte(`__webpack_require__.p="/_next/";`)
	out = string(rewriteJS(next))
	if !strings.Contains(out, `__webpack_require__.p="/_next/"`) {
		t.Fatalf("non-root webpack public path should be preserved: %s", out)
	}
}

func TestRewriteManifest(t *testing.T) {
	in := []byte(`{
		"start_url": "/",
		"scope": "/",
		"icons": [{"src": "/icon.png"}],
		"shortcuts": [{"url": "/new"}],
		"screenshots": [{"src": "/shot.png"}],
		"share_target": {"action": "/share"},
		"file_handlers": [{"action": "/open"}]
	}`)
	var m map[string]interface{}
	if err := json.Unmarshal(rewriteManifest(in), &m); err != nil {
		t.Fatal(err)
	}
	if m["start_url"] != "./" {
		t.Errorf("start_url = %v", m["start_url"])
	}
	if m["scope"] != "./" {
		t.Errorf("scope = %v", m["scope"])
	}
	icons := m["icons"].([]interface{})
	if icons[0].(map[string]interface{})["src"] != "./icon.png" {
		t.Errorf("icon src = %v", icons[0])
	}
}

func TestRewriteImportMaps(t *testing.T) {
	in := `<html><head><script type="importmap">{"imports":{"app":"/app.js","cdn":"https://cdn.example.com/x.js"}}</script></head></html>`
	out := rewriteImportMaps(in)
	if !strings.Contains(out, `"./app.js"`) {
		t.Fatalf("import map path not rewritten: %s", out)
	}
	if !strings.Contains(out, `https://cdn.example.com/x.js`) {
		t.Fatalf("absolute import map URL should be preserved: %s", out)
	}
}

func TestRewriteScriptAvoidsDoublePrefix(t *testing.T) {
	script := rewriteScriptFor("/myapp")
	if !strings.Contains(script, `u.startsWith(p+'?')||u.startsWith(p+'#')`) {
		t.Fatalf("hasBase should treat query and fragment as base-path boundaries: %s", script)
	}
	if strings.Contains(script, `window.location.pathname.replace`) {
		t.Fatalf("configured base path should not be inferred from window.location")
	}
}

func TestHistoryURLChecksPreserveQueryAndFragment(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is required to execute the interceptor script")
	}

	script := rewriteScriptFor("/myapp")
	script = strings.TrimPrefix(script, "<script>")
	script = strings.TrimSuffix(script, "</script>")

	dir := t.TempDir()
	path := filepath.Join(dir, "history_check.js")
	src := `
const calls = [];
const loc = {
  pathname: '/myapp/dashboard',
  search: '',
  hash: '',
  origin: 'http://example.test',
  host: 'example.test',
  href: 'http://example.test/myapp/dashboard',
  replace() {},
  assign() {},
};
function Location() {}
Location.prototype.replace = function() {};
Location.prototype.assign = function() {};
Object.defineProperty(Location.prototype, 'href', {
  get() { return loc.href; },
  set(v) { loc.href = v; },
  configurable: true,
});
const history = {
  pushState(s, t, u) { calls.push(['push', u]); loc.href = String(u); },
  replaceState(s, t, u) { calls.push(['replace', u]); loc.href = String(u); },
};
const sessionStorage = {
  data: {},
  getItem(k) { return this.data[k] || null; },
  setItem(k, v) { this.data[k] = String(v); },
};
const document = {
  readyState: 'complete',
  documentElement: {},
  addEventListener() {},
};
function MutationObserver() {}
MutationObserver.prototype.observe = function() {};
function XMLHttpRequest() {}
XMLHttpRequest.prototype.open = function() {};
function WebSocket() {}
WebSocket.prototype = {};
WebSocket.CONNECTING = 0; WebSocket.OPEN = 1; WebSocket.CLOSING = 2; WebSocket.CLOSED = 3;
function EventSource() {}
EventSource.prototype = {};
const window = {
  location: loc,
  history,
  sessionStorage,
  fetch() {},
  WebSocket,
  EventSource,
  addEventListener() {},
  dispatchEvent() {},
  __adaptrBaseInject: true,
};
global.window = window;
global.history = history;
global.document = document;
global.sessionStorage = sessionStorage;
global.Location = Location;
global.MutationObserver = MutationObserver;
global.XMLHttpRequest = XMLHttpRequest;
global.WebSocket = WebSocket;
global.EventSource = EventSource;
global.navigator = {};
global.PopStateEvent = function() {};
` + script + `
function last(kind) {
  for (let i = calls.length - 1; i >= 0; i--) {
    if (calls[i][0] === kind) return calls[i][1];
  }
  return null;
}
const cases = [
  ['/myapp?tab=settings', '/myapp?tab=settings'],
  ['/myapp#section', '/myapp#section'],
  ['/myapp/dashboard?tab=settings', '/myapp/dashboard?tab=settings'],
  ['/dashboard?tab=settings', '/myapp/dashboard?tab=settings'],
  ['/myapp', '/myapp'],
  ['/myapplication', '/myapp/myapplication'],
];
for (const [input, want] of cases) {
  history.pushState(null, '', input);
  const got = last('push');
  if (got !== want) {
    console.error('pushState(' + input + ') => ' + got + ', want ' + want);
    process.exit(1);
  }
  history.replaceState(null, '', input);
  const gotReplace = last('replace');
  if (gotReplace !== want) {
    console.error('replaceState(' + input + ') => ' + gotReplace + ', want ' + want);
    process.exit(1);
  }
}
`
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, path)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("interceptor history checks failed: %v\n%s", err, out)
	}
}
