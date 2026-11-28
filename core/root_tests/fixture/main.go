// Loopback-only E2E fixture. Never connects to the requested external address.
package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"time"

	D "github.com/miekg/dns"
)

func discardN(r io.Reader, n int) error { _, err := io.CopyN(io.Discard, r, int64(n)); return err }

func destination(r io.Reader) (net.IP, uint16, error) {
	var at [1]byte
	if _, err := io.ReadFull(r, at[:]); err != nil {
		return nil, 0, err
	}
	n := 0
	domain := at[0] == 3
	switch at[0] {
	case 1:
		n = 4
	case 4:
		n = 16
	case 3:
		var size [1]byte
		if _, err := io.ReadFull(r, size[:]); err != nil {
			return nil, 0, err
		}
		n = int(size[0])
	default:
		return nil, 0, fmt.Errorf("unsupported address")
	}
	b := make([]byte, n+2)
	if _, err := io.ReadFull(r, b); err != nil {
		return nil, 0, err
	}
	ip := net.IP(b[:n])
	if domain {
		if !strings.HasSuffix(strings.TrimSuffix(strings.ToLower(string(b[:n])), "."), ".bettbox.test") {
			return nil, 0, fmt.Errorf("not a controlled fixture hostname")
		}
		ip = net.IPv4(203, 0, 113, 9)
	}
	return ip, binary.BigEndian.Uint16(b[n:]), nil
}

func reply(w io.Writer, code byte, port uint16) {
	_, _ = w.Write([]byte{5, code, 0, 1, 127, 0, 0, 1, byte(port >> 8), byte(port)})
}

func allowed(ip net.IP) bool {
	return ip.Equal(net.ParseIP("203.0.113.9")) || ip.Equal(net.ParseIP("2001:db8::9"))
}

func socks(c net.Conn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(12 * time.Second))
	var head [3]byte
	if _, err := io.ReadFull(c, head[:2]); err != nil || head[0] != 5 || discardN(c, int(head[1])) != nil {
		return
	}
	if _, err := c.Write([]byte{5, 0}); err != nil {
		return
	}
	if _, err := io.ReadFull(c, head[:]); err != nil || head[0] != 5 {
		return
	}
	ip, port, err := destination(c)
	if err != nil {
		return
	}
	switch head[1] {
	case 1:
		if !allowed(ip) || port != 18081 {
			reply(c, 2, 0)
			return
		}
		l, err := net.Dial("tcp4", "127.0.0.1:18081")
		if err != nil {
			reply(c, 1, 0)
			return
		}
		defer l.Close()
		log.Printf("SOCKS TCP target=%s port=%d", ip, port)
		reply(c, 0, 18081)
		go func() { _, _ = io.Copy(l, c); _ = l.Close() }()
		_, _ = io.Copy(c, l)
	case 3:
		u, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			reply(c, 1, 0)
			return
		}
		defer u.Close()
		reply(c, 0, uint16(u.LocalAddr().(*net.UDPAddr).Port))
		_ = u.SetDeadline(time.Now().Add(10 * time.Second))
		go func() { _, _ = io.Copy(io.Discard, c); _ = u.Close() }()
		for {
			b := make([]byte, 4096)
			n, remote, err := u.ReadFromUDP(b)
			if err != nil {
				return
			}
			if n < 10 || b[0] != 0 || b[1] != 0 || b[2] != 0 {
				continue
			}
			reader := bytes.NewReader(b[3:n])
			ip, port, err := destination(reader)
			off := n - reader.Len()
			if err != nil || !allowed(ip) || port != 18084 || off == n {
				continue
			}
			log.Printf("SOCKS UDP target=%s port=%d bytes=%d", ip, port, n-off)
			_, _ = u.WriteToUDP(append(b[:off:off], []byte("bbx-udp:"+string(b[off:n]))...), remote)
		}
	default:
		reply(c, 7, 0)
	}
}

func main() {
	ln, err := net.Listen("tcp4", "127.0.0.1:18083")
	if err != nil {
		log.Fatal(err)
	}
	httpLn, err := net.Listen("tcp4", "127.0.0.1:18081")
	if err != nil {
		log.Fatal(err)
	}
	h := &http.Server{ReadHeaderTimeout: 3 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.Printf("HTTP fixture request; method=%s", r.Method)
		fmt.Fprint(w, "bettbox-fixture-ok\n")
	})}
	go func() { log.Fatal(h.Serve(httpLn)) }()
	dnsHandler := D.HandlerFunc(func(w D.ResponseWriter, r *D.Msg) {
		m := new(D.Msg)
		m.SetReply(r)
		if len(r.Question) == 1 {
			log.Printf("DNS fixture query %s type=%d", r.Question[0].Name, r.Question[0].Qtype)
		}
		if len(r.Question) == 1 && strings.HasSuffix(strings.ToLower(r.Question[0].Name), ".bettbox.test.") {
			q := r.Question[0]
			if q.Qtype == D.TypeA {
				m.Answer = []D.RR{&D.A{Hdr: D.RR_Header{Name: q.Name, Rrtype: D.TypeA, Class: D.ClassINET, Ttl: 0}, A: net.IPv4(203, 0, 113, 9)}}
			}
		} else {
			m.Rcode = D.RcodeNameError
		}
		_ = w.WriteMsg(m)
	})
	for _, network := range []string{"tcp", "udp"} {
		go func() { log.Fatal(D.ListenAndServe("127.0.0.1:18053", network, dnsHandler)) }()
	}
	log.Print("fixture listening (loopback only)")
	for {
		c, err := ln.Accept()
		if err != nil {
			log.Fatal(err)
		}
		go socks(c)
	}
}
