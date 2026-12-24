package bbs

import (
	"context"
	"errors"
	"testing"
)

func TestSpamhaus(t *testing.T) {
	old := lookupHost
	defer func() { lookupHost = old }()
	asked := ""
	lookupHost = func(_ context.Context, name string) ([]string, error) {
		asked = name
		switch name {
		case "4.3.2.1.zen.spamhaus.org":
			return []string{"127.0.0.4"}, nil
		case "5.3.2.1.zen.spamhaus.org":
			return []string{"127.255.255.254"}, nil
		}
		return nil, errors.New("no such host")
	}
	for ip, want := range map[string]bool{"1.2.3.4": true, "::ffff:1.2.3.4": true, "1.2.3.5": false, "1.2.3.6": false} {
		if got := spamhausListed(ip); got != want {
			t.Error(ip, got)
		}
	}
	asked = ""
	for _, ip := range []string{"127.0.0.1", "10.2.3.4", "192.168.1.1", "2001:db8::1", "x"} {
		if spamhausListed(ip) || asked != "" {
			t.Error(ip, asked)
		}
	}
}
