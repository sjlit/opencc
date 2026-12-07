package esl

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"
)

type connection struct {
	conn    net.Conn
	reader  *bufio.Reader
	writer  *bufio.Writer
	mutex   sync.Mutex
	timeout time.Duration
}

func dialConnection(ctx context.Context, addr string, timeout time.Duration) (*connection, error) {
	dialer := &net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	return &connection{
		conn:    conn,
		reader:  bufio.NewReaderSize(conn, 64*1024),
		writer:  bufio.NewWriterSize(conn, 16*1024),
		timeout: timeout,
	}, nil
}

func (c *connection) close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	return c.conn.Close()
}

func (c *connection) setDeadline(ctx context.Context) func() {
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(c.timeout)
	}
	_ = c.conn.SetDeadline(deadline)
	return func() {
		_ = c.conn.SetDeadline(time.Time{})
	}
}

func (c *connection) auth(ctx context.Context, password string) error {
	deadline := c.setDeadline(ctx)
	defer deadline()

	msg, err := readMessage(c.reader)
	if err != nil {
		return err
	}
	switch msg.contentType() {
	case ContentTypeAuthRequest:
		if err = writeCommand(c.writer, "auth "+password); err != nil {
			return err
		}
		if err = c.writer.Flush(); err != nil {
			return err
		}
		reply, err := readMessage(c.reader)
		if err != nil {
			return err
		}
		if !reply.isOK() {
			if e := reply.replyError(); e != nil {
				return fmt.Errorf("%w: %v", ErrAuthFailed, e)
			}
			return ErrAuthFailed
		}
		return nil
	case ContentTypeCommandReply:
		// 某些网关/代理会先返回 command/reply，只要不是 -ERR 就认为已认证。
		if !msg.isOK() {
			if e := msg.replyError(); e != nil {
				return fmt.Errorf("%w: %v", ErrAuthFailed, e)
			}
			return ErrAuthFailed
		}
		return nil
	default:
		return fmt.Errorf("%w: unexpected content-type %q", ErrAuthFailed, msg.contentType())
	}
}

func (c *connection) sendRecv(ctx context.Context, command string) (*message, error) {
	c.mutex.Lock()
	defer c.mutex.Unlock()

	deadline := c.setDeadline(ctx)
	defer deadline()

	if err := writeCommand(c.writer, command); err != nil {
		return nil, err
	}
	if err := c.writer.Flush(); err != nil {
		return nil, err
	}
	msg, err := readMessage(c.reader)
	if err != nil {
		return nil, err
	}
	switch msg.contentType() {
	case ContentTypeDisconnected:
		return nil, ErrDisconnected
	case ContentTypeCommandReply, ContentTypeAPIResponse:
		return msg, nil
	default:
		return nil, fmt.Errorf("unexpected esl reply content-type %q", msg.contentType())
	}
}

func (c *connection) sendMsg(ctx context.Context, uuid string, headers map[string]string) (*message, error) {
	c.mutex.Lock()
	defer c.mutex.Unlock()

	deadline := c.setDeadline(ctx)
	defer deadline()

	if err := writeSendMsg(c.writer, uuid, headers); err != nil {
		return nil, err
	}
	if err := c.writer.Flush(); err != nil {
		return nil, err
	}
	msg, err := readMessage(c.reader)
	if err != nil {
		return nil, err
	}
	switch msg.contentType() {
	case ContentTypeDisconnected:
		return nil, ErrDisconnected
	case ContentTypeCommandReply:
		return msg, nil
	default:
		return nil, fmt.Errorf("unexpected esl sendmsg reply content-type %q", msg.contentType())
	}
}

func isClosedError(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, net.ErrClosed) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrClosedPipe) ||
		strings.Contains(err.Error(), "use of closed network connection")
}
