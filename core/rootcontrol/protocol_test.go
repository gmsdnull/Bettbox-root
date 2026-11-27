package rootcontrol

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"testing"
)

func TestSignedRequestAndSequencedReplies(t *testing.T) {
	key := bytes.Repeat([]byte{9}, 32)
	server, client := net.Pipe()
	defer client.Close()
	done := make(chan error, 1)
	go func() {
		defer server.Close()
		s, r, e := Accept(server, key)
		if e == nil && (r.Method != "status" || !json.Valid(r.Data)) {
			e = errors.New("wire request mismatch")
		}
		if e == nil {
			e = s.Send(Response{OK: true, Data: 123})
		}
		if e == nil {
			e = s.Send(Response{OK: true, Event: &Event{Type: "log", Data: "next"}})
		}
		done <- e
	}()
	s, e := Dial(client, key, "status", nil)
	if e != nil {
		t.Fatal(e)
	}
	r, e := s.Receive()
	if e != nil || !r.OK || r.Data != float64(123) {
		t.Fatalf("reply = %#v (%v)", r, e)
	}
	r, e = s.Receive()
	if e != nil || r.Event == nil || r.Event.Type != "log" {
		t.Fatalf("event = %#v (%v)", r, e)
	}
	if e = <-done; e != nil {
		t.Fatal(e)
	}
}

func TestWrongKeyRejectedBeforeDisclosure(t *testing.T) {
	server, client := net.Pipe()
	done := make(chan error, 1)
	go func() { defer server.Close(); _, _, e := Accept(server, bytes.Repeat([]byte{1}, 32)); done <- e }()
	_, e := Dial(client, bytes.Repeat([]byte{2}, 32), "stop", nil)
	_ = client.Close()
	if !errors.Is(e, ErrAuth) {
		t.Fatalf("client error: %v", e)
	}
	if e = <-done; e == nil {
		t.Fatal("wrong key authenticated")
	}
}

func TestOversizeAndVersion(t *testing.T) {
	var h [4]byte
	binary.LittleEndian.PutUint32(h[:], MaxFrame+1)
	if _, e := ReadFrame(bytes.NewReader(h[:]), MaxFrame); !errors.Is(e, ErrFrame) {
		t.Fatalf("frame error: %v", e)
	}
	server, client := net.Pipe()
	defer client.Close()
	done := make(chan error, 1)
	go func() { defer server.Close(); _, _, e := Accept(server, make([]byte, 32)); done <- e }()
	if e := writeJSON(client, greeting{Version: Version + 1}); e != nil {
		t.Fatal(e)
	}
	b, e := ReadFrame(client, 1024)
	if e != nil {
		t.Fatal(e)
	}
	var g greeting
	if Decode(b, &g) != nil || g.Version != Version || g.Proof != "" {
		t.Fatal("unexpected version response")
	}
	if e = <-done; !errors.Is(e, ErrVersion) {
		t.Fatal(e)
	}
}
