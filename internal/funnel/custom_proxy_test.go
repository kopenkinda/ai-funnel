package funnel

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	core "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

// socksFixture is a SOCKS5 server that wants a login and connects every
// hostname to upstream, so a name only it can resolve still works. It returns
// its URL and the hostnames it was asked for.
func socksFixture(t *testing.T, upstream string) (string, <-chan string) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	hosts := make(chan string, 16)
	serve := func(client net.Conn) {
		defer client.Close()
		read := func(n int) []byte {
			b := make([]byte, n)
			if _, err := io.ReadFull(client, b); err != nil {
				return make([]byte, n)
			}
			return b
		}
		read(int(read(2)[1]))
		_, _ = client.Write([]byte{5, 2})
		user := string(read(int(read(2)[1])))
		if password := string(read(int(read(1)[0]))); user != "fixture-user" || password != "fixture:p@ss" {
			_, _ = client.Write([]byte{1, 1})
			return
		}
		_, _ = client.Write([]byte{1, 0})
		// Address type 3 is a hostname: the client did not resolve it.
		if read(4)[3] != 3 {
			return
		}
		host := string(read(int(read(1)[0])))
		read(2)
		hosts <- host
		server, err := net.Dial("tcp", upstream)
		if err != nil {
			return
		}
		defer server.Close()
		_, _ = client.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 80})
		go func() { _, _ = io.Copy(server, client); _ = server.Close() }()
		_, _ = io.Copy(client, server)
	}
	go func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			go serve(client)
		}
	}()
	return "socks5h://fixture-user:fixture%3Ap%40ss@" + listener.Addr().String(), hosts
}

// Drives the dashboard and provider routes as the browser and a client do.
func TestCustomProxy(t *testing.T) {
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if strings.HasSuffix(r.URL.Path, "/models") {
			_, _ = w.Write([]byte(`{"data":[{"id":"model-a"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"model":"model-a","usage":{"total_tokens":12}}`))
	}))
	defer upstream.Close()
	address := strings.TrimPrefix(upstream.URL, "http://")
	first, firstHosts := socksFixture(t, address)
	second, secondHosts := socksFixture(t, address)
	store, err := NewStore(t.TempDir(), "custom-proxy-test-dashboard")
	if err != nil {
		t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	a := &App{store: store, core: core.NewManager(store, nil, nil)}
	call := func(method, path, token string, body any) (int, string) {
		t.Helper()
		payload, _ := json.Marshal(body)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(method, path, strings.NewReader(string(payload)))
		c.Request.Header.Set("Authorization", "Bearer "+token)
		if strings.HasPrefix(path, "/api/") {
			a.dashboard(c)
		} else {
			a.provider(c)
		}
		if strings.Contains(w.Body.String(), "fixture-user") || strings.Contains(w.Body.String(), "ss@") {
			t.Fatalf("%s %s returned the proxy login: %s", method, path, w.Body)
		}
		return w.Code, w.Body.String()
	}
	dashboard := func(method, path string, body any, want int) string {
		t.Helper()
		status, text := call(method, "/api/connections"+path, "custom-proxy-test-dashboard", body)
		if status != want {
			t.Fatalf("%s %s: %d %s", method, path, status, text)
		}
		return text
	}
	send := func(want int) {
		t.Helper()
		before := requests.Load()
		status, body := call("POST", "/providers/custom/"+onlyConnection(store).ID+"/v1/responses", "client-test-token", gin.H{"model": "model-a"})
		if status != want || (want != 200 && requests.Load() != before) {
			t.Fatalf("request: %d, %d upstream requests, %s", status, requests.Load()-before, body)
		}
	}
	through := func(hosts <-chan string, want string) {
		t.Helper()
		select {
		case host := <-hosts:
			if host != want {
				t.Fatalf("proxy was asked for %q", host)
			}
		default:
			t.Fatal("the request did not use the expected proxy")
		}
	}

	dashboard("POST", "", gin.H{"provider": "custom", "baseUrl": "http://upstream.invalid/v1", "apiKey": "sk-upstream", "proxyUrl": first}, 201)
	through(firstHosts, "upstream.invalid")
	conn := onlyConnection(store)
	if err := store.change(func(d *diskState) error {
		d.Keys["client"] = Key{ID: "client", Hash: digest("client-test-token"), Enabled: true, Grants: []Grant{{ConnectionID: conn.ID}}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	path, account := "/"+conn.ID, "/"+conn.ID+"/accounts/"+conn.CustomAccounts[0].ID
	send(200)

	// The dashboard sends back the address it was shown, which has no login.
	dashboard("PATCH", path, gin.H{"name": "Renamed", "proxyUrl": publicProxy(first)}, 200)
	if got := onlyConnection(store).ProxyURL; got != first {
		t.Fatalf("an unchanged proxy lost its login: %q", got)
	}

	// The key's own proxy replaces the connection's. Clearing it goes back.
	dashboard("PATCH", account, gin.H{"proxyUrl": second}, 200)
	send(200)
	through(secondHosts, "upstream.invalid")

	// The upstream is reachable directly, and must still not be.
	dashboard("PATCH", path, gin.H{"baseUrl": upstream.URL + "/v1", "proxyUrl": "socks5://127.0.0.1:1"}, 200)
	dashboard("PATCH", account, gin.H{"proxyUrl": strings.Replace(second, "fixture%3A", "wrong", 1)}, 200)
	send(502)
	dashboard("PATCH", account, gin.H{"proxyUrl": ""}, 200)
	send(502)
	dashboard("PATCH", path, gin.H{"proxyUrl": ""}, 200)
	send(200)

	for _, bad := range []string{"http://host:1080", "host:1080", "socks5://host", "socks5://host:99999", "socks5://:fixture-user@host:1080", "socks5://fixture-user:a/b@host:1080"} {
		dashboard("PATCH", path, gin.H{"proxyUrl": bad}, 400)
	}
}

func onlyConnection(s *Store) Connection {
	for _, conn := range s.read().Connections {
		if conn.isCustom() {
			return conn
		}
	}
	return Connection{}
}

func TestCustomWebsocketProxy(t *testing.T) {
	f := newCustomWSFixture(t, nil)
	var hosts <-chan string
	f.edit(t, func(d *diskState) {
		c := d.Connections["custom-test"]
		c.ProxyURL, hosts = socksFixture(t, strings.TrimSuffix(strings.TrimPrefix(c.BaseURL, "http://"), "/api"))
		c.BaseURL = "http://upstream.invalid/api"
		d.Connections[c.ID] = c
	})
	ws := f.dial(t)
	customWSSend(t, ws, `{"type":"response.create","model":"model-a","input":[]}`)
	customWSRead(t, ws, "response.completed", 0)
	if host := <-hosts; host != "upstream.invalid" {
		t.Fatalf("proxy was asked for %q", host)
	}
	f.edit(t, func(d *diskState) {
		c := d.Connections["custom-test"]
		c.ProxyURL = "socks5://127.0.0.1:1"
		d.Connections[c.ID] = c
	})
	if _, response, err := websocket.DefaultDialer.Dial(f.url, http.Header{"Authorization": {"Bearer client-test-token"}}); err == nil || response == nil || response.StatusCode != 502 || f.upgrades.Load() != 1 {
		t.Fatalf("a dead proxy did not refuse the socket: %v", err)
	}
}
