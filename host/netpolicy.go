package host

import (
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/genkami/llm-lab/esobridge/protocol"
)

// addrPattern is one --allow-listen / --allow-dial rule.
type addrPattern struct {
	host    string // lower case; "*" matches any host
	port    int
	anyPort bool
}

func parseAddrPatterns(specs []string) ([]addrPattern, error) {
	out := make([]addrPattern, 0, len(specs))
	for _, s := range specs {
		host, port, err := net.SplitHostPort(s)
		if err != nil {
			return nil, fmt.Errorf("invalid address pattern %q: want HOST:PORT", s)
		}
		p := addrPattern{host: strings.ToLower(host)}
		if port == "*" {
			p.anyPort = true
		} else if p.port, err = parsePort(port); err != nil {
			return nil, fmt.Errorf("invalid address pattern %q: bad port", s)
		}
		out = append(out, p)
	}
	return out, nil
}

func parsePort(s string) (int, error) {
	n, err := strconv.ParseUint(s, 10, 16)
	if err != nil {
		return 0, err
	}
	return int(n), nil
}

// checkAddr validates a guest-supplied address against a rule set and
// returns it in canonical form.
func checkAddr(rules []addrPattern, addr []byte) (string, protocol.Errno) {
	host, portStr, err := net.SplitHostPort(string(addr))
	if err != nil {
		return "", protocol.EINVAL
	}
	port, err := parsePort(portStr)
	if err != nil {
		return "", protocol.EINVAL
	}
	lower := strings.ToLower(host)
	for _, r := range rules {
		if (r.host == "*" || r.host == lower) && (r.anyPort || r.port == port) {
			return net.JoinHostPort(host, strconv.Itoa(port)), protocol.OK
		}
	}
	return "", protocol.EACCES
}
