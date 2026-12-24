package remote

import (
	"net/netip"
	"slices"
	"testing"
)

func TestClassify(t *testing.T) {
	own := []netip.Addr{netip.MustParseAddr("203.0.113.9"), netip.MustParseAddr("10.1.1.1")}
	for a, want := range map[string]reach{"8.8.8.8": public, "2606:4700::1111": public, "127.0.0.1": self, "::1": self, "::ffff:127.0.0.1": self, "10.1.1.1": self,
		"203.0.113.9": self, "10.1.1.2": closed, "192.168.0.1": closed, "172.16.5.5": closed, "169.254.169.254": closed, "100.64.1.1": closed, "0.0.0.0": closed, "::": closed,
		"224.0.0.1": closed, "255.255.255.255": closed, "fe80::1": closed, "fd00::1": closed, "::ffff:192.168.0.1": closed, "64:ff9b::a00:1": closed, "64:ff9b::808:808": public,
		"64:ff9b::7f00:1": closed, "2002:7f00:1::": closed, "2002:c0a8:1::1": closed} {
		if got := classify(netip.MustParseAddr(a), own); got != want {
			t.Errorf("%s: %d, not %d", a, got, want)
		}
	}
}

func TestBuffer(t *testing.T) {
	b := NewBuffer(10)
	for _, s := range []string{"\x1b[31mred\x1b[0m\r\n\x1b]0;title\x07ab\tc\r\n12345678901", "2\r\nabc\rX\r\nsch\xc3", "\xb6n \xe9\b!\r\n$ "} {
		b.Write([]byte(s))
	}
	if got, want := b.Tail(9), []string{"red", "ab      c", "1234567890", "12", "Xbc", "schön !", "$ "}; !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}

func TestTelnet(t *testing.T) {
	c := &telnet{rows: 22}
	text, reply := c.feed([]byte("\xff\xfd\x18\xff\xfb\x01a\xff"))
	if string(text) != "a" || string(reply) != "\xff\xfb\x18\xff\xfd\x01" {
		t.Errorf("%q %q", text, reply)
	}
	text, reply = c.feed([]byte("\xffb\r\x00\xff\xfa\x18\x01\xff\xf0c\xff\xfd\x1f\xff\xfd\x22"))
	if string(text) != "\xffb\rc" || string(reply) != "\xff\xfa\x18\x00DUMB\xff\xf0\xff\xfb\x1f\xff\xfa\x1f\x00O\x00\x16\xff\xf0\xff\xfc\x22" {
		t.Errorf("%q %q", text, reply)
	}
}
