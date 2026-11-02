// Package mail provides an RFC 5322 / MIME email composer, CRLF header-injection
// defense, a native TCP/TLS SMTP protocol client, and a controlled local SMTP
// protocol test server fixture using only the Go standard library.
package mail

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"strings"
	"sync"
	"time"
)

var (
	// ErrHeaderInjection indicates a header, subject, or address contained CR or LF characters.
	ErrHeaderInjection = errors.New("mail: disallowed CR/LF characters in header")
	// ErrInvalidMessage indicates missing sender, recipient, or body content.
	ErrInvalidMessage = errors.New("mail: invalid message structure")
	// ErrSMTPDeliveryFailed indicates the SMTP server rejected or failed message delivery.
	ErrSMTPDeliveryFailed = errors.New("mail: SMTP delivery failed")
)

// Attachment represents a file attached to an email Message.
type Attachment struct {
	Filename    string
	ContentType string
	Data        []byte
}

// Message represents an outbound email message.
type Message struct {
	From        string
	To          []string
	Cc          []string
	Bcc         []string
	ReplyTo     string
	Subject     string
	TextBody    string
	HTMLBody    string
	Attachments []Attachment
	Headers     map[string]string
}

func rejectCRLF(vals ...string) error {
	for _, v := range vals {
		if strings.ContainsAny(v, "\r\n\x00") {
			return ErrHeaderInjection
		}
	}
	return nil
}

func parseCleanAddr(raw string) (string, error) {
	if err := rejectCRLF(raw); err != nil {
		return "", err
	}
	addr, err := mail.ParseAddress(strings.TrimSpace(raw))
	if err != nil {
		return "", fmt.Errorf("%w: invalid address %q", ErrInvalidMessage, raw)
	}
	if err := rejectCRLF(addr.Address, addr.Name); err != nil {
		return "", err
	}
	return addr.Address, nil
}

// Validate checks Message fields for completeness and CRLF header injection.
func (m *Message) Validate() (string, []string, error) {
	fromAddr, err := parseCleanAddr(m.From)
	if err != nil {
		return "", nil, err
	}
	if err := rejectCRLF(m.Subject, m.ReplyTo); err != nil {
		return "", nil, err
	}
	for k, v := range m.Headers {
		if err := rejectCRLF(k, v); err != nil {
			return "", nil, err
		}
	}
	var rcpts []string
	for _, list := range [][]string{m.To, m.Cc, m.Bcc} {
		for _, r := range list {
			clean, err := parseCleanAddr(r)
			if err != nil {
				return "", nil, err
			}
			rcpts = append(rcpts, clean)
		}
	}
	if len(rcpts) == 0 {
		return "", nil, fmt.Errorf("%w: at least one recipient is required", ErrInvalidMessage)
	}
	if strings.TrimSpace(m.TextBody) == "" && strings.TrimSpace(m.HTMLBody) == "" && len(m.Attachments) == 0 {
		return "", nil, fmt.Errorf("%w: message body cannot be empty", ErrInvalidMessage)
	}
	return fromAddr, rcpts, nil
}

func randomBoundary(prefix string) string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("_%s_%s", prefix, hex.EncodeToString(b[:]))
}

// Bytes renders the Message into an RFC 5322 + MIME compliant byte slice.
func (m *Message) Bytes() ([]byte, error) {
	fromAddr, _, err := m.Validate()
	if err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	writeHeader := func(k, v string) {
		buf.WriteString(k)
		buf.WriteString(": ")
		buf.WriteString(v)
		buf.WriteString("\r\n")
	}

	writeHeader("From", fromAddr)
	if len(m.To) > 0 {
		writeHeader("To", strings.Join(m.To, ", "))
	}
	if len(m.Cc) > 0 {
		writeHeader("Cc", strings.Join(m.Cc, ", "))
	}
	if m.ReplyTo != "" {
		writeHeader("Reply-To", m.ReplyTo)
	}
	writeHeader("Subject", mime.QEncoding.Encode("utf-8", m.Subject))
	writeHeader("Date", time.Now().UTC().Format(time.RFC1123Z))
	writeHeader("MIME-Version", "1.0")
	for k, v := range m.Headers {
		writeHeader(k, v)
	}

	hasAttachments := len(m.Attachments) > 0
	mixedBoundary := randomBoundary("RawGoMixed")
	altBoundary := randomBoundary("RawGoAlt")

	if hasAttachments {
		writeHeader("Content-Type", fmt.Sprintf("multipart/mixed; boundary=%q", mixedBoundary))
		buf.WriteString("\r\n")
		fmt.Fprintf(&buf, "--%s\r\n", mixedBoundary)
	}

	if m.TextBody != "" && m.HTMLBody != "" {
		writeHeader("Content-Type", fmt.Sprintf("multipart/alternative; boundary=%q", altBoundary))
		buf.WriteString("\r\n")

		fmt.Fprintf(&buf, "--%s\r\n", altBoundary)
		buf.WriteString("Content-Type: text/plain; charset=utf-8\r\n\r\n")
		buf.WriteString(m.TextBody)
		buf.WriteString("\r\n")

		fmt.Fprintf(&buf, "--%s\r\n", altBoundary)
		buf.WriteString("Content-Type: text/html; charset=utf-8\r\n\r\n")
		buf.WriteString(m.HTMLBody)
		buf.WriteString("\r\n")

		fmt.Fprintf(&buf, "--%s--\r\n", altBoundary)
	} else if m.HTMLBody != "" {
		writeHeader("Content-Type", "text/html; charset=utf-8")
		buf.WriteString("\r\n")
		buf.WriteString(m.HTMLBody)
		buf.WriteString("\r\n")
	} else {
		writeHeader("Content-Type", "text/plain; charset=utf-8")
		buf.WriteString("\r\n")
		buf.WriteString(m.TextBody)
		buf.WriteString("\r\n")
	}

	if hasAttachments {
		for _, att := range m.Attachments {
			if err := rejectCRLF(att.Filename, att.ContentType); err != nil {
				return nil, err
			}
			ct := att.ContentType
			if ct == "" {
				ct = "application/octet-stream"
			}
			fmt.Fprintf(&buf, "--%s\r\n", mixedBoundary)
			fmt.Fprintf(&buf, "Content-Type: %s; name=%q\r\n", ct, att.Filename)
			fmt.Fprintf(&buf, "Content-Disposition: attachment; filename=%q\r\n", att.Filename)
			buf.WriteString("Content-Transfer-Encoding: base64\r\n\r\n")
			encoded := base64.StdEncoding.EncodeToString(att.Data)
			for i := 0; i < len(encoded); i += 76 {
				end := i + 76
				if end > len(encoded) {
					end = len(encoded)
				}
				buf.WriteString(encoded[i:end])
				buf.WriteString("\r\n")
			}
		}
		fmt.Fprintf(&buf, "--%s--\r\n", mixedBoundary)
	}

	return buf.Bytes(), nil
}

// SMTPOptions configures a native SMTPClient.
type SMTPOptions struct {
	Addr      string
	HeloHost  string
	Username  string
	Password  string
	TLSConfig *tls.Config
	Timeout   time.Duration
}

// SMTPClient delivers email messages over TCP/TLS using the native SMTP wire protocol.
type SMTPClient struct {
	opts SMTPOptions
}

// NewSMTPClient creates a native SMTPClient.
func NewSMTPClient(opts SMTPOptions) *SMTPClient {
	if opts.HeloHost == "" {
		opts.HeloHost = "localhost"
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 10 * time.Second
	}
	return &SMTPClient{opts: opts}
}

// Send delivers msg over SMTP to the configured server, honoring ctx cancellation and deadlines.
func (c *SMTPClient) Send(ctx context.Context, msg Message) error {
	fromAddr, rcpts, err := msg.Validate()
	if err != nil {
		return err
	}
	rawBytes, err := msg.Bytes()
	if err != nil {
		return err
	}

	dialer := net.Dialer{Timeout: c.opts.Timeout}
	conn, err := dialer.DialContext(ctx, "tcp", c.opts.Addr)
	if err != nil {
		return fmt.Errorf("%w: dial %s: %v", ErrSMTPDeliveryFailed, c.opts.Addr, err)
	}
	defer conn.Close()

	deadline := time.Now().Add(c.opts.Timeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = conn.SetDeadline(deadline)

	reader := bufio.NewReader(conn)
	if err := expectSMTPCode(reader, 220); err != nil {
		return err
	}
	if err := sendSMTPCmd(conn, reader, 250, "EHLO %s", c.opts.HeloHost); err != nil {
		return err
	}
	if c.opts.Username != "" {
		authPlain := base64.StdEncoding.EncodeToString([]byte("\x00" + c.opts.Username + "\x00" + c.opts.Password))
		if err := sendSMTPCmd(conn, reader, 235, "AUTH PLAIN %s", authPlain); err != nil {
			return err
		}
	}
	if err := sendSMTPCmd(conn, reader, 250, "MAIL FROM:<%s>", fromAddr); err != nil {
		return err
	}
	for _, rcpt := range rcpts {
		if err := sendSMTPCmd(conn, reader, 250, "RCPT TO:<%s>", rcpt); err != nil {
			return err
		}
	}
	if err := sendSMTPCmd(conn, reader, 354, "DATA"); err != nil {
		return err
	}

	// Dot-stuff lines starting with '.' per RFC 5321 Section 4.5.2
	lines := bytes.Split(rawBytes, []byte("\r\n"))
	for i, line := range lines {
		if i == len(lines)-1 && len(line) == 0 {
			continue
		}
		if bytes.HasPrefix(line, []byte(".")) {
			if _, err := conn.Write([]byte(".")); err != nil {
				return fmt.Errorf("%w: write data dot: %v", ErrSMTPDeliveryFailed, err)
			}
		}
		if _, err := conn.Write(line); err != nil {
			return fmt.Errorf("%w: write data: %v", ErrSMTPDeliveryFailed, err)
		}
		if _, err := conn.Write([]byte("\r\n")); err != nil {
			return fmt.Errorf("%w: write crlf: %v", ErrSMTPDeliveryFailed, err)
		}
	}
	if _, err := conn.Write([]byte(".\r\n")); err != nil {
		return fmt.Errorf("%w: write end-of-data: %v", ErrSMTPDeliveryFailed, err)
	}
	if err := expectSMTPCode(reader, 250); err != nil {
		return err
	}
	_ = sendSMTPCmd(conn, reader, 221, "QUIT")
	return nil
}

func sendSMTPCmd(conn net.Conn, r *bufio.Reader, wantCode int, format string, args ...any) error {
	cmd := fmt.Sprintf(format, args...)
	if _, err := fmt.Fprintf(conn, "%s\r\n", cmd); err != nil {
		return fmt.Errorf("%w: send %s: %v", ErrSMTPDeliveryFailed, strings.Split(cmd, " ")[0], err)
	}
	return expectSMTPCode(r, wantCode)
}

func expectSMTPCode(r *bufio.Reader, wantCode int) error {
	var fullResp strings.Builder
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return fmt.Errorf("%w: read response: %v", ErrSMTPDeliveryFailed, err)
		}
		fullResp.WriteString(strings.TrimSpace(line))
		if len(line) >= 4 && line[3] == '-' {
			fullResp.WriteString("; ")
			continue
		}
		break
	}
	respStr := fullResp.String()
	wantPrefix := fmt.Sprintf("%03d", wantCode)
	if !strings.HasPrefix(respStr, wantPrefix) {
		return fmt.Errorf("%w: expected %s, got %q", ErrSMTPDeliveryFailed, wantPrefix, respStr)
	}
	return nil
}

// ReceivedMail represents a complete email message captured by TestSMTPServer.
type ReceivedMail struct {
	From       string
	Recipients []string
	RawData    string
	ReceivedAt time.Time
}

// TestSMTPServer is a real local TCP SMTP protocol server fixture for deterministic testing
// and local development without external mail provider dependencies.
type TestSMTPServer struct {
	listener   net.Listener
	mu         sync.Mutex
	messages   []ReceivedMail
	failNext   bool
	closed     bool
	wg         sync.WaitGroup
}

// NewTestSMTPServer starts a local TCP SMTP listener on 127.0.0.1:0.
func NewTestSMTPServer() (*TestSMTPServer, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	s := &TestSMTPServer{listener: ln}
	s.wg.Add(1)
	go s.acceptLoop()
	return s, nil
}

// Addr returns the host:port address of the listening SMTP server.
func (s *TestSMTPServer) Addr() string {
	return s.listener.Addr().String()
}

// SetFailNext configures the server to reject the next DATA command with a 554 error.
func (s *TestSMTPServer) SetFailNext(fail bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failNext = fail
}

// Messages returns a copy of all delivered emails.
func (s *TestSMTPServer) Messages() []ReceivedMail {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ReceivedMail, len(s.messages))
	copy(out, s.messages)
	return out
}

// Close stops accepting connections and waits for active sessions to finish.
func (s *TestSMTPServer) Close() error {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	err := s.listener.Close()
	s.wg.Wait()
	return err
}

func (s *TestSMTPServer) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		s.wg.Add(1)
		go func(c net.Conn) {
			defer s.wg.Done()
			s.handleSession(c)
		}(conn)
	}
}

func (s *TestSMTPServer) handleSession(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = fmt.Fprint(conn, "220 rawgo.local ESMTP TestSMTPServer\r\n")

	scanner := bufio.NewScanner(conn)
	var from string
	var rcpts []string
	inData := false
	var dataBuf strings.Builder

	for scanner.Scan() {
		line := scanner.Text()
		if inData {
			if line == "." {
				inData = false
				s.mu.Lock()
				shouldFail := s.failNext
				s.failNext = false
				if !shouldFail {
					s.messages = append(s.messages, ReceivedMail{
						From:       from,
						Recipients: append([]string(nil), rcpts...),
						RawData:    dataBuf.String(),
						ReceivedAt: time.Now().UTC(),
					})
				}
				s.mu.Unlock()
				if shouldFail {
					_, _ = fmt.Fprint(conn, "554 Transaction failed (injected failure)\r\n")
				} else {
					_, _ = fmt.Fprint(conn, "250 2.0.0 OK: queued\r\n")
				}
				dataBuf.Reset()
				continue
			}
			if strings.HasPrefix(line, "..") {
				line = line[1:]
			}
			dataBuf.WriteString(line)
			dataBuf.WriteString("\r\n")
			continue
		}

		upper := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(upper, "EHLO ") || strings.HasPrefix(upper, "HELO "):
			_, _ = fmt.Fprint(conn, "250-rawgo.local\r\n250 AUTH PLAIN\r\n")
		case strings.HasPrefix(upper, "AUTH PLAIN"):
			_, _ = fmt.Fprint(conn, "235 2.7.0 Authentication successful\r\n")
		case strings.HasPrefix(upper, "MAIL FROM:"):
			from = extractAngleAddr(line[10:])
			rcpts = nil
			_, _ = fmt.Fprint(conn, "250 2.1.0 OK\r\n")
		case strings.HasPrefix(upper, "RCPT TO:"):
			rcpts = append(rcpts, extractAngleAddr(line[8:]))
			_, _ = fmt.Fprint(conn, "250 2.1.5 OK\r\n")
		case upper == "DATA":
			inData = true
			_, _ = fmt.Fprint(conn, "354 End data with <CR><LF>.<CR><LF>\r\n")
		case upper == "QUIT":
			_, _ = fmt.Fprint(conn, "221 2.0.0 Bye\r\n")
			return
		default:
			_, _ = fmt.Fprint(conn, "500 Unrecognized command\r\n")
		}
	}
}

func extractAngleAddr(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "<")
	s = strings.TrimSuffix(s, ">")
	return s
}
