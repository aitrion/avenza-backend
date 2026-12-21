package mailer

import (
	"bufio"
	"context"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/mail"
	"strings"
	"testing"
	"time"

	"github.com/mr-keshavraj/avenza-backend/internal/platform/config"
)

func TestBuildMIME(t *testing.T) {
	raw, err := buildMIME("no-reply@avenza.example", "AVENZA", Message{
		To: "asha@example.com", Subject: "Your code – AVENZA", Text: "Code: 123456", HTML: "<p>Code: <b>123456</b></p>",
	}, time.Unix(1_700_000_000, 0))
	if err != nil {
		t.Fatal(err)
	}

	msg, err := mail.ReadMessage(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got := msg.Header.Get("To"); got != "asha@example.com" {
		t.Errorf("To = %q", got)
	}
	subj, _ := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	if subj != "Your code – AVENZA" {
		t.Errorf("Subject = %q", subj)
	}
	if !strings.Contains(msg.Header.Get("From"), "no-reply@avenza.example") {
		t.Errorf("From = %q", msg.Header.Get("From"))
	}
	if !strings.HasSuffix(msg.Header.Get("Message-ID"), "@avenza.example>") {
		t.Errorf("Message-ID = %q", msg.Header.Get("Message-ID"))
	}

	_, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil {
		t.Fatal(err)
	}
	mr := multipart.NewReader(msg.Body, params["boundary"])
	var types []string
	for {
		p, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(p) // multipart decodes quoted-printable
		types = append(types, p.Header.Get("Content-Type"))
		if !strings.Contains(string(body), "123456") {
			t.Errorf("part %s lost its content: %q", p.Header.Get("Content-Type"), body)
		}
	}
	if len(types) != 2 {
		t.Fatalf("parts = %v, want text and html", types)
	}
}

func TestBuildMIMERejectsHeaderInjection(t *testing.T) {
	for _, m := range []Message{
		{To: "a@example.com\r\nBcc: evil@example.com", Subject: "x"},
		{To: "a@example.com", Subject: "x\nBcc: evil@example.com"},
	} {
		if _, err := buildMIME("f@example.com", "AVENZA", m, time.Now()); !errors.Is(err, ErrInvalidHeader) {
			t.Errorf("err = %v, want ErrInvalidHeader", err)
		}
	}
	if _, err := buildMIME("f@example.com", "AVENZA", Message{To: "not-an-address"}, time.Now()); err == nil {
		t.Error("invalid recipient accepted")
	}
}

func TestMemory(t *testing.T) {
	m := NewMemory()
	_ = m.Send(context.Background(), Message{To: "a@example.com", Subject: "1"})
	_ = m.Send(context.Background(), Message{To: "b@example.com", Subject: "2"})
	_ = m.Send(context.Background(), Message{To: "A@example.com", Subject: "3"})

	if got, ok := m.LastTo("a@example.com"); !ok || got.Subject != "3" {
		t.Errorf("LastTo = %+v, %v", got, ok)
	}
	if len(m.Messages()) != 3 {
		t.Errorf("Messages = %d, want 3", len(m.Messages()))
	}
	m.Reset()
	if _, ok := m.LastTo("a@example.com"); ok {
		t.Error("message survived Reset")
	}
	m.Err = errors.New("down")
	if err := m.Send(context.Background(), Message{To: "a@example.com"}); err == nil {
		t.Error("Err not returned")
	}
}

// TestSMTPSenderAgainstFakeServer runs a minimal SMTP conversation over a
// local TCP socket (no TLS, no auth, like Mailpit).
func TestSMTPSenderAgainstFakeServer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	received := make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		r := bufio.NewReader(conn)
		write := func(s string) { _, _ = conn.Write([]byte(s + "\r\n")) }
		write("220 fake ESMTP")
		var data strings.Builder
		inData := false
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			if inData {
				if line == ".\r\n" {
					inData = false
					write("250 queued")
					continue
				}
				data.WriteString(line)
				continue
			}
			switch cmd := strings.ToUpper(strings.TrimSpace(line)); {
			case strings.HasPrefix(cmd, "EHLO"):
				write("250-fake")
				write("250 8BITMIME")
			case strings.HasPrefix(cmd, "MAIL FROM"), strings.HasPrefix(cmd, "RCPT TO"):
				write("250 ok")
			case cmd == "DATA":
				inData = true
				write("354 go ahead")
			case cmd == "QUIT":
				write("221 bye")
				received <- data.String()
				return
			default:
				write("502 unsupported")
			}
		}
	}()

	port := ln.Addr().(*net.TCPAddr).Port
	s := NewSMTP(config.SMTPConfig{Host: "127.0.0.1", Port: port, TLS: config.SMTPTLSNone, From: "no-reply@avenza.local", FromName: "AVENZA", Timeout: 5 * time.Second})
	if err := s.Send(context.Background(), Message{To: "asha@example.com", Subject: "Hi", Text: "Code 654321", HTML: "<p>Code 654321</p>"}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	select {
	case data := <-received:
		if !strings.Contains(data, "To: asha@example.com") || !strings.Contains(data, "654321") {
			t.Errorf("server received unexpected data:\n%s", data)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server received nothing")
	}
}

func TestSMTPSenderStartTLSRequired(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		r := bufio.NewReader(conn)
		_, _ = conn.Write([]byte("220 fake\r\n"))
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			if strings.HasPrefix(strings.ToUpper(line), "EHLO") {
				_, _ = conn.Write([]byte("250 fake\r\n"))
				continue
			}
			_, _ = conn.Write([]byte("221 bye\r\n"))
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	s := NewSMTP(config.SMTPConfig{Host: "127.0.0.1", Port: port, TLS: config.SMTPTLSStartTLS, From: "no-reply@avenza.local", Timeout: 5 * time.Second})
	err = s.Send(context.Background(), Message{To: "asha@example.com", Subject: "Hi"})
	if err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("err = %v, want a STARTTLS error", err)
	}
}
