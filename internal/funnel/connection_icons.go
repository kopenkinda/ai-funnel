package funnel

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/net/publicsuffix"
)

// A custom connection can show the icon from its service's own website. The
// file is stored as served and never decoded here: browsers decode icons in a
// sandbox, and the dashboard shows a bundled icon when one does not load.

// Icons live in the state file, which is rewritten on every change.
const maxIconBytes = 256 << 10

var iconHTTP = &http.Client{
	Timeout: 5 * time.Second,
	// No proxy, so the dialer sees the address the request really goes to.
	Transport: &http.Transport{
		DialContext:       (&net.Dialer{Control: publicAddressOnly}).DialContext,
		ForceAttemptHTTP2: true,
		IdleConnTimeout:   10 * time.Second,
	},
	CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if r.URL.Scheme != "https" || len(via) > 4 {
			return fmt.Errorf("icon redirect rejected")
		}
		// Go adds the previous URL, which would tell another site this host.
		r.Header.Del("Referer")
		return nil
	},
}

// Ranges that Go counts as public but that can lead into a private network:
// carrier NAT and Tailscale, benchmarking, NAT64 and 6to4.
var nonPublicNetworks = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2002::/16"),
}

// publicAddressOnly keeps a website from pointing the lookup at the server's
// own network. It runs on the resolved address of every connection, so
// redirects and changing DNS answers cannot get around it.
func publicAddressOnly(_, address string, _ syscall.RawConn) error {
	target, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	ip := target.Addr().Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || slices.ContainsFunc(nonPublicNetworks, func(p netip.Prefix) bool { return p.Contains(ip) }) {
		return fmt.Errorf("icon address is not public")
	}
	return nil
}

func connectionIconURL(conn Connection) string {
	if len(conn.Icon) == 0 {
		return ""
	}
	return "/api/connections/" + conn.ID + "/icon?v=" + digest(string(conn.Icon))[:16]
}

// findConnectionIcon looks on the base URL's host, then on its registrable
// domain, since API hosts rarely serve an icon themselves.
func findConnectionIcon(ctx context.Context, client *http.Client, baseURL string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	host := urlHost(baseURL)
	domain, err := publicsuffix.EffectiveTLDPlusOne(host)
	if _, notIP := netip.ParseAddr(host); err != nil || notIP == nil {
		return nil, fmt.Errorf("icon source must be a domain")
	}
	for _, host := range slices.Compact([]string{host, domain}) {
		origin := &url.URL{Scheme: "https", Host: host, Path: "/"}
		var links []string
		if page, final, err := fetchIconResource(ctx, client, origin.String()); err == nil {
			links = iconLinks(page, final)
		}
		for _, link := range append(links, origin.String()+"apple-touch-icon.png", origin.String()+"favicon.ico") {
			icon, _, err := fetchIconResource(ctx, client, link)
			if err == nil && len(icon) <= maxIconBytes && iconType(icon) != "" {
				return icon, nil
			}
		}
	}
	return nil, fmt.Errorf("no icon found")
}

func urlHost(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// fetchIconResource returns the start of a page or icon and its final URL.
func fetchIconResource(ctx context.Context, client *http.Client, address string) ([]byte, *url.URL, error) {
	if data, ok := strings.CutPrefix(address, "data:"); ok {
		header, payload, _ := strings.Cut(data, ",")
		text, err := url.PathUnescape(payload)
		if err == nil && strings.HasSuffix(header, ";base64") {
			icon, err := base64.StdEncoding.DecodeString(text)
			return icon, nil, err
		}
		return []byte(text), nil, err
	}
	request, err := http.NewRequestWithContext(ctx, "GET", address, nil)
	if err != nil {
		return nil, nil, err
	}
	if request.URL.Scheme != "https" {
		return nil, nil, fmt.Errorf("icon address must use HTTPS")
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		return nil, nil, fmt.Errorf("icon unavailable")
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	return data, response.Request.URL, err
}

// iconLinks returns a page's icons, best first. Touch icons lead because they
// have an opaque background, so they are readable in both themes.
func iconLinks(page []byte, base *url.URL) []string {
	type candidate struct {
		href string
		size int
	}
	var found []candidate
	tokenizer := html.NewTokenizer(bytes.NewReader(page))
	for kind := tokenizer.Next(); kind != html.ErrorToken; kind = tokenizer.Next() {
		tag := tokenizer.Token()
		if tag.Data != "link" {
			continue
		}
		attributes := map[string]string{}
		for _, attribute := range tag.Attr {
			attributes[attribute.Key] = attribute.Val
		}
		rel := strings.Fields(strings.ToLower(attributes["rel"]))
		touch := contains(rel, "apple-touch-icon")
		if attributes["href"] == "" || (!touch && !contains(rel, "icon")) {
			continue
		}
		size := 0
		_, _ = fmt.Sscanf(attributes["sizes"], "%d", &size)
		if touch {
			size += 1 << 20
		}
		found = append(found, candidate{attributes["href"], size})
	}
	slices.SortStableFunc(found, func(a, b candidate) int { return cmp.Compare(b.size, a.size) })
	var links []string
	for _, c := range found[:min(len(found), 6)] {
		if address, err := base.Parse(c.href); err == nil {
			links = append(links, address.String())
		}
	}
	return links
}

// iconType names the image format, or is empty when the data is not an image.
func iconType(data []byte) string {
	if kind := http.DetectContentType(data); strings.HasPrefix(kind, "image/") {
		return kind
	}
	// SVG has no signature. Its root element tells it from an HTML page.
	decoder := xml.NewDecoder(bytes.NewReader(data))
	for {
		token, err := decoder.Token()
		if err != nil {
			return ""
		}
		if root, ok := token.(xml.StartElement); ok {
			if root.Name.Local == "svg" {
				return "image/svg+xml"
			}
			return ""
		}
	}
}
