package scanner

import (
	"context"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// bannerServer 是 127.0.0.1 上先发问候 Banner 的 TCP 服务, 返回端口.
func bannerServer(t *testing.T, banner string) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(5 * time.Second))
				_, _ = c.Write([]byte(banner))
				buf := make([]byte, 512)
				for {
					if _, err := c.Read(buf); err != nil {
						return
					}
				}
			}()
		}
	}()
	return mustPort(t, ln.Addr().String())
}

func scanAll(t *testing.T, ports ...int) map[int]Observation {
	t.Helper()
	var mu sync.Mutex
	out := map[int]Observation{}
	s := &Scan{IP: "127.0.0.1", Ports: ports, OnOpen: func(o Observation) {
		mu.Lock()
		out[o.Port] = o
		mu.Unlock()
	}}
	if err := s.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	return out
}

// The scan identifies the protocol and keeps the banner; what software and version it is, is the fingerprint rules' call.
func TestScanIdentifiesProtocolsAndKeepsBanners(t *testing.T) {
	ftp := bannerServer(t, "220 (vsFTPd 3.0.5)\r\n")
	ssh := bannerServer(t, "SSH-2.0-OpenSSH_9.6p1 Ubuntu-3ubuntu13\r\n")
	got := scanAll(t, ftp, ssh)

	if o := got[ftp]; o.Protocol != "ftp" || !strings.Contains(o.RawBanner, "vsFTPd 3.0.5") {
		t.Fatalf("ftp observation = %+v, want ftp with its banner", o)
	}
	// SSH: identified from the identification line, without logging in.
	if o := got[ssh]; o.Protocol != "ssh" || !strings.Contains(o.RawBanner, "OpenSSH_9.6p1") {
		t.Fatalf("ssh observation = %+v, want ssh with its identification line", o)
	}
}

func TestResolveReadsTheSystemResolver(t *testing.T) {
	r, err := Resolve(context.Background(), "localhost")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(r.A, "127.0.0.1") || len(r.CNAME) != 0 {
		t.Fatalf("localhost resolves to %+v, want 127.0.0.1 and no CNAME", r)
	}
}
