package esl

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/textproto"
	"strconv"
	"strings"
)

const (
	ContentTypeAuthRequest  = "auth/request"
	ContentTypeCommandReply = "command/reply"
	ContentTypeAPIResponse  = "api/response"
	ContentTypeEventPlain   = "text/event-plain"
	ContentTypeEventJSON    = "text/event-json"
	ContentTypeDisconnected = "text/disconnect-notice"

	maxMessageSize = 16 << 20 // 16 MiB
)

var (
	ErrDisconnected = errors.New("esl disconnected")
	ErrAuthFailed   = errors.New("esl auth failed")
)

type message struct {
	header textproto.MIMEHeader
	body   []byte
}

func (m *message) contentType() string {
	return m.header.Get("Content-Type")
}

func (m *message) isOK() bool {
	reply := m.header.Get("Reply-Text")
	return strings.HasPrefix(reply, "+OK")
}

func (m *message) replyError() error {
	reply := m.header.Get("Reply-Text")
	if reply == "" {
		return errors.New("esl: empty reply")
	}
	if strings.HasPrefix(reply, "-ERR") {
		return errors.New(strings.TrimSpace(strings.TrimPrefix(reply, "-ERR")))
	}
	return fmt.Errorf("esl: unexpected reply %q", reply)
}

func readMessage(r *bufio.Reader) (*message, error) {
	tr := textproto.NewReader(r)
	header, err := tr.ReadMIMEHeader()
	if err != nil {
		return nil, err
	}
	length := 0
	if raw := header.Get("Content-Length"); raw != "" {
		length, err = strconv.Atoi(raw)
		if err != nil {
			return nil, fmt.Errorf("invalid Content-Length %q: %w", raw, err)
		}
		if length < 0 || length > maxMessageSize {
			return nil, fmt.Errorf("invalid Content-Length %d", length)
		}
	}
	var body []byte
	if length > 0 {
		body = make([]byte, length)
		if _, err = io.ReadFull(r, body); err != nil {
			return nil, err
		}
	}
	return &message{header: header, body: body}, nil
}

func writeCommand(w io.Writer, command string) error {
	_, err := fmt.Fprintf(w, "%s\r\n\r\n", strings.TrimSpace(command))
	return err
}

func writeSendMsg(w io.Writer, uuid string, headers map[string]string) error {
	var b strings.Builder
	b.WriteString("sendmsg")
	if uuid != "" {
		b.WriteByte(' ')
		b.WriteString(strings.TrimSpace(uuid))
	}
	b.WriteString("\r\n")
	for k, v := range headers {
		b.WriteString(strings.TrimSpace(k))
		b.WriteString(": ")
		b.WriteString(strings.TrimSpace(v))
		b.WriteString("\r\n")
	}
	b.WriteString("\r\n")
	_, err := io.WriteString(w, b.String())
	return err
}
