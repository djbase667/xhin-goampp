//go:build windows

package core

import (
	"bufio"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"goampp/internal/packages"
)

// Apache HTTPS detection. Xhin GoAmpp does not configure SSL itself, but a
// user can enable it (mod_ssl + conf/extra/httpd-ssl.conf) in the built-in
// editor. While Apache runs, a watcher reads the effective config to find
// the HTTPS ports it declares and confirms each one actually accepts a TCP
// connection, so the Services page can show "SSL :443" next to Apache.

var (
	apacheSSLMu    sync.Mutex
	apacheSSLPorts []int
	apacheSSLOnce  sync.Once
)

// ApacheSSLPorts returns the HTTPS ports the running Apache answers on, as
// last seen by the background watcher. It never blocks on the network.
func ApacheSSLPorts() []int {
	apacheSSLOnce.Do(func() { go watchApacheSSL() })
	apacheSSLMu.Lock()
	defer apacheSSLMu.Unlock()
	return slices.Clone(apacheSSLPorts)
}

func watchApacheSSL() {
	updateApacheSSL()
	t := time.NewTicker(4 * time.Second)
	defer t.Stop()
	for range t.C {
		updateApacheSSL()
	}
}

func updateApacheSSL() {
	var ports []int
	if App != nil {
		for _, ms := range App.Services {
			if ms == nil || ms.Conf == nil || ms.Conf.Name != "Apache" || ms.Service == nil || !ms.Service.Running() {
				continue
			}
			spec, ok := packages.DownloadCatalog["Apache"]
			if !ok {
				continue
			}
			root := filepath.Join(App.BaseDir, filepath.FromSlash(spec.InstallDir))
			for _, l := range apacheSSLListens(root) {
				if l.port != ms.Conf.Port && portAnswers(l) && !slices.Contains(ports, l.port) {
					ports = append(ports, l.port)
				}
			}
		}
	}
	slices.Sort(ports)

	apacheSSLMu.Lock()
	changed := !slices.Equal(apacheSSLPorts, ports)
	apacheSSLPorts = ports
	apacheSSLMu.Unlock()
	if changed {
		UiRefreshServices()
	}
}

type apacheListen struct {
	host string
	port int
}

func portAnswers(l apacheListen) bool {
	host := l.host
	switch host {
	case "", "*", "0.0.0.0", "::":
		host = "127.0.0.1"
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(l.port)), 400*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

var (
	apacheCfgListenRe  = regexp.MustCompile(`(?i)^Listen\s+(\S+)(?:\s+(\S+))?`)
	apacheCfgIncludeRe = regexp.MustCompile(`(?i)^Include(?:Optional)?\s+"?([^"]+?)"?\s*$`)
	apacheCfgDefineRe  = regexp.MustCompile(`(?i)^Define\s+(\w+)\s+"?([^"]*?)"?\s*$`)
	apacheCfgRootRe    = regexp.MustCompile(`(?i)^ServerRoot\s+"?([^"]*?)"?\s*$`)
	apacheCfgSSLModRe  = regexp.MustCompile(`(?i)^LoadModule\s+ssl_module\s`)
	apacheCfgSSLOnRe   = regexp.MustCompile(`(?i)^SSLEngine\s+on\b`)
	apacheCfgVhostRe   = regexp.MustCompile(`(?i)^<VirtualHost\s+([^>]+)>`)
	apacheCfgVhostEnd  = regexp.MustCompile(`(?i)^</VirtualHost>`)
	apacheCfgVarRe     = regexp.MustCompile(`\$\{(\w+)\}`)
)

// apacheSSLListens reads conf/httpd.conf under serverRoot, follows its
// Include directives, and returns the Listen addresses that serve HTTPS:
// those marked "https", those used by a <VirtualHost> with "SSLEngine on",
// and a plain "Listen 443". Nothing is returned unless mod_ssl is loaded.
func apacheSSLListens(serverRoot string) []apacheListen {
	p := &apacheCfgParser{
		root:     serverRoot,
		defines:  map[string]string{},
		visited:  map[string]bool{},
		listens:  map[int]apacheListen{},
		protos:   map[int]string{},
		sslVhost: map[int]bool{},
	}
	p.parse(filepath.Join(serverRoot, "conf", "httpd.conf"), 0)
	if !p.sslLoaded {
		return nil
	}
	var out []apacheListen
	for port, l := range p.listens {
		if strings.EqualFold(p.protos[port], "https") || p.sslVhost[port] || (port == 443 && p.protos[port] == "") {
			out = append(out, l)
		}
	}
	slices.SortFunc(out, func(a, b apacheListen) int { return a.port - b.port })
	return out
}

type apacheCfgParser struct {
	root      string
	defines   map[string]string
	visited   map[string]bool
	sslLoaded bool
	listens   map[int]apacheListen
	protos    map[int]string
	sslVhost  map[int]bool
}

func (p *apacheCfgParser) expand(s string) string {
	return apacheCfgVarRe.ReplaceAllStringFunc(s, func(m string) string {
		if v, ok := p.defines[apacheCfgVarRe.FindStringSubmatch(m)[1]]; ok {
			return v
		}
		return m
	})
}

func (p *apacheCfgParser) parse(path string, depth int) {
	if depth > 6 {
		return
	}
	key := strings.ToLower(filepath.Clean(path))
	if p.visited[key] {
		return
	}
	p.visited[key] = true

	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

	var vhostPorts []int
	vhostSSL := false
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if m := apacheCfgDefineRe.FindStringSubmatch(line); m != nil {
			p.defines[m[1]] = p.expand(m[2])
			continue
		}
		line = p.expand(line)
		switch {
		case apacheCfgRootRe.MatchString(line):
			if r := apacheCfgRootRe.FindStringSubmatch(line)[1]; r != "" {
				p.root = filepath.FromSlash(r)
			}
		case apacheCfgSSLModRe.MatchString(line):
			p.sslLoaded = true
		case apacheCfgListenRe.MatchString(line):
			m := apacheCfgListenRe.FindStringSubmatch(line)
			if host, port, ok := splitApacheAddr(m[1]); ok {
				p.listens[port] = apacheListen{host: host, port: port}
				p.protos[port] = m[2]
			}
		case apacheCfgIncludeRe.MatchString(line):
			pattern := filepath.FromSlash(apacheCfgIncludeRe.FindStringSubmatch(line)[1])
			if !filepath.IsAbs(pattern) {
				pattern = filepath.Join(p.root, pattern)
			}
			matches, _ := filepath.Glob(pattern)
			for _, m := range matches {
				if fi, err := os.Stat(m); err == nil && !fi.IsDir() {
					p.parse(m, depth+1)
				}
			}
		case apacheCfgVhostRe.MatchString(line):
			vhostPorts = vhostPorts[:0]
			vhostSSL = false
			for _, addr := range strings.Fields(apacheCfgVhostRe.FindStringSubmatch(line)[1]) {
				if _, port, ok := splitApacheAddr(addr); ok {
					vhostPorts = append(vhostPorts, port)
				}
			}
		case apacheCfgSSLOnRe.MatchString(line):
			vhostSSL = true
		case apacheCfgVhostEnd.MatchString(line):
			if vhostSSL {
				for _, port := range vhostPorts {
					p.sslVhost[port] = true
				}
			}
			vhostPorts = vhostPorts[:0]
			vhostSSL = false
		}
	}
}

// splitApacheAddr parses "443", "0.0.0.0:443", "[::]:443" or
// "_default_:443" into a host and a port.
func splitApacheAddr(addr string) (string, int, bool) {
	host := ""
	portStr := addr
	if i := strings.LastIndex(addr, ":"); i >= 0 {
		host, portStr = addr[:i], addr[i+1:]
	}
	host = strings.Trim(host, "[]")
	if host == "_default_" {
		host = ""
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 65535 {
		return "", 0, false
	}
	return host, port, true
}
