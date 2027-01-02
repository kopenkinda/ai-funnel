package funnel

import (
	"cmp"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/proxy"
)

// customProxyURL returns the SOCKS5 proxy an upstream key's requests use, or
// empty for a direct connection. The key's own proxy replaces the connection's.
func customProxyURL(conn Connection, account CustomAccount) string {
	return cmp.Or(account.ProxyURL, conn.ProxyURL)
}

// dialThroughProxy opens upstream connections through a SOCKS5 proxy, which
// also resolves the upstream's hostname. Every failure is a failed dial, so
// nothing falls back to a direct connection. The timeout covers the SOCKS
// handshake too: a proxy such as ssh -D accepts connections while its own link
// is down and then never answers.
func dialThroughProxy(proxyURL string) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		parsed, err := url.Parse(proxyURL)
		if err != nil {
			return nil, err
		}
		dialer, err := proxy.FromURL(parsed, &net.Dialer{})
		if err != nil {
			return nil, err
		}
		return dialer.(proxy.ContextDialer).DialContext(ctx, network, address)
	}
}

// One client per proxy URL, so requests reuse its connections.
var customProxyClients sync.Map

func customClient(proxyURL string) *http.Client {
	if proxyURL == "" {
		return customHTTP
	}
	client, ok := customProxyClients.Load(proxyURL)
	if !ok {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.Proxy, transport.DialContext = nil, dialThroughProxy(proxyURL)
		client, _ = customProxyClients.LoadOrStore(proxyURL, &http.Client{Transport: transport, CheckRedirect: customHTTP.CheckRedirect})
	}
	return client.(*http.Client)
}

// publicProxy is the proxy address without its login.
func publicProxy(proxyURL string) string {
	parsed, err := url.Parse(proxyURL)
	if err != nil {
		return ""
	}
	parsed.User = nil
	return parsed.String()
}

// setProxy applies a dashboard edit: nil keeps the saved proxy and an empty
// value removes it. The dashboard only knows the address without its login, so
// getting that back unchanged keeps the login too.
func setProxy(saved, given *string) error {
	if given == nil {
		return nil
	}
	value := strings.TrimSpace(*given)
	if value == publicProxy(*saved) {
		return nil
	}
	if value != "" {
		parsed, err := url.Parse(value)
		if err != nil || len(value) > 2048 || (parsed.Scheme != "socks5" && parsed.Scheme != "socks5h") || parsed.Hostname() == "" || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
			return fmt.Errorf("Supply a proxy URL such as socks5h://user:password@host:1080. Percent-encode special characters in the login.")
		}
		if port, err := strconv.Atoi(parsed.Port()); err != nil || port < 1 || port > 65535 {
			return fmt.Errorf("Supply the proxy's port, such as socks5h://host:1080.")
		}
		if parsed.User != nil {
			password, _ := parsed.User.Password()
			if name := parsed.User.Username(); name == "" || len(name) > 255 || len(password) > 255 {
				return fmt.Errorf("Supply a proxy username, and keep it and the password to 255 bytes each.")
			}
		}
	}
	*saved = value
	return nil
}
