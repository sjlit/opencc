package fake

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"

	"github.com/sjlit/opencc/internal/esl"
)

type APIHandler func(command string) (string, error)

type Server struct {
	listener net.Listener

	mutex   sync.Mutex
	clients map[*client]struct{}
	readers map[*client]struct{}
	closed  bool

	Password       string
	APIHandler     APIHandler
	BGAPIHandler   func(command string) (string, error)
	SendMsgHandler func(uuid string, headers map[string]string) error
}

type client struct {
	conn net.Conn
	mu   sync.Mutex
}

func Start(addr string) (*Server, error) {
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	s := &Server{
		listener: ln,
		clients:  make(map[*client]struct{}),
		readers:  make(map[*client]struct{}),
		APIHandler: func(string) (string, error) {
			return "OK", nil
		},
	}
	go s.acceptLoop()
	return s, nil
}

func (s *Server) Addr() string {
	return s.listener.Addr().String()
}

func (s *Server) Close() error {
	s.mutex.Lock()
	if s.closed {
		s.mutex.Unlock()
		return nil
	}
	s.closed = true
	clients := make([]*client, 0, len(s.clients))
	for c := range s.clients {
		clients = append(clients, c)
	}
	s.clients = make(map[*client]struct{})
	s.readers = make(map[*client]struct{})
	s.mutex.Unlock()

	err := s.listener.Close()
	for _, c := range clients {
		_ = c.conn.Close()
	}
	return err
}

func (s *Server) SendEvent(event *esl.Event) error {
	if event == nil {
		return nil
	}
	var b strings.Builder
	for k, v := range event.Values() {
		fmt.Fprintf(&b, "%s: %s\n", k, v)
	}
	body := []byte(b.String())
	msg := fmt.Sprintf("Content-Type: %s\r\nContent-Length: %d\r\n\r\n%s", esl.ContentTypeEventPlain, len(body), body)

	s.mutex.Lock()
	readers := make([]*client, 0, len(s.readers))
	for c := range s.readers {
		readers = append(readers, c)
	}
	s.mutex.Unlock()

	for _, c := range readers {
		if err := c.writeString(msg); err != nil {
			s.removeClient(c)
		}
	}
	return nil
}

func (s *Server) acceptLoop() {
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		c := &client{conn: conn}
		s.mutex.Lock()
		if s.closed {
			s.mutex.Unlock()
			_ = conn.Close()
			return
		}
		s.clients[c] = struct{}{}
		s.mutex.Unlock()
		go s.handle(c)
	}
}

func (s *Server) handle(c *client) {
	defer s.removeClient(c)
	br := bufio.NewReader(c.conn)

	if err := c.writeString("Content-Type: auth/request\r\n\r\n"); err != nil {
		return
	}
	cmd, _, err := readRequest(br)
	if err != nil {
		return
	}
	if !strings.HasPrefix(strings.ToLower(cmd), "auth ") {
		return
	}
	if s.Password != "" {
		got := strings.TrimSpace(cmd[len("auth "):])
		if got != s.Password {
			_ = c.writeString("Content-Type: command/reply\r\nReply-Text: -ERR invalid password\r\n\r\n")
			return
		}
	}
	if err = c.writeString("Content-Type: command/reply\r\nReply-Text: +OK accepted\r\n\r\n"); err != nil {
		return
	}

	for {
		var headers map[string]string
		cmd, headers, err = readRequest(br)
		if err != nil {
			return
		}
		switch {
		case strings.HasPrefix(cmd, "event "):
			if err = c.writeString("Content-Type: command/reply\r\nReply-Text: +OK event listener enabled plain\r\n\r\n"); err != nil {
				return
			}
			s.mutex.Lock()
			s.readers[c] = struct{}{}
			s.mutex.Unlock()
			// 事件连接之后不再处理命令，等待客户端关闭。
			_, _ = io.Copy(io.Discard, br)
			return
		case strings.HasPrefix(cmd, "api "):
			command := strings.TrimSpace(strings.TrimPrefix(cmd, "api "))
			body, err := s.APIHandler(command)
			if err != nil {
				body = "-ERR " + err.Error()
			}
			if err = c.writeResponse(esl.ContentTypeAPIResponse, []byte(body), nil); err != nil {
				return
			}
		case strings.HasPrefix(cmd, "bgapi "):
			jobID := "fake-job-uuid"
			if s.BGAPIHandler != nil {
				command := strings.TrimSpace(strings.TrimPrefix(cmd, "bgapi "))
				jobID, err = s.BGAPIHandler(command)
				if err != nil {
					jobID = "fake-job-uuid"
					if writeErr := c.writeResponse(esl.ContentTypeCommandReply, nil, map[string]string{
						"Reply-Text": "-ERR " + err.Error(),
					}); writeErr != nil {
						return
					}
					continue
				}
			}
			if err = c.writeResponse(esl.ContentTypeCommandReply, nil, map[string]string{
				"Reply-Text": "+OK Job-UUID: " + jobID,
				"Job-UUID":   jobID,
			}); err != nil {
				return
			}
		case strings.HasPrefix(cmd, "sendmsg"):
			if s.SendMsgHandler != nil {
				uuid := strings.TrimSpace(strings.TrimPrefix(cmd, "sendmsg"))
				if err = s.SendMsgHandler(uuid, headers); err != nil {
					if writeErr := c.writeResponse(esl.ContentTypeCommandReply, nil, map[string]string{
						"Reply-Text": "-ERR " + err.Error(),
					}); writeErr != nil {
						return
					}
					continue
				}
			}
			if err = c.writeResponse(esl.ContentTypeCommandReply, nil, map[string]string{
				"Reply-Text": "+OK",
			}); err != nil {
				return
			}
		default:
			if err = c.writeResponse(esl.ContentTypeCommandReply, nil, map[string]string{
				"Reply-Text": "-ERR unknown command",
			}); err != nil {
				return
			}
		}
	}
}

func (s *Server) removeClient(c *client) {
	s.mutex.Lock()
	delete(s.clients, c)
	delete(s.readers, c)
	s.mutex.Unlock()
	_ = c.conn.Close()
}

func readRequest(br *bufio.Reader) (command string, headers map[string]string, err error) {
	headers = make(map[string]string)
	line, err := br.ReadString('\n')
	if err != nil {
		return "", nil, err
	}
	command = strings.TrimSpace(line)
	for {
		line, err = br.ReadString('\n')
		if err != nil {
			return "", nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			return command, headers, nil
		}
		idx := strings.IndexByte(line, ':')
		if idx > 0 {
			headers[strings.TrimSpace(line[:idx])] = strings.TrimSpace(line[idx+1:])
		}
	}
}

func (c *client) writeString(s string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, err := io.WriteString(c.conn, s)
	return err
}

func (c *client) writeResponse(contentType string, body []byte, headers map[string]string) error {
	var b strings.Builder
	fmt.Fprintf(&b, "Content-Type: %s\r\n", contentType)
	for k, v := range headers {
		fmt.Fprintf(&b, "%s: %s\r\n", k, v)
	}
	fmt.Fprintf(&b, "Content-Length: %d\r\n\r\n", len(body))
	b.Write(body)
	return c.writeString(b.String())
}
