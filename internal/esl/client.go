package esl

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sjlit/opencc/internal/metrics"
)

// defaultSubscriptions must keep HEARTBEAT before CUSTOM: FreeSWITCH treats
// the tokens after CUSTOM as custom-event subclass filters, so putting CUSTOM
// in the middle of the list silently stops HEARTBEAT delivery. The custom
// filters themselves must follow CUSTOM.
var defaultSubscriptions = []string{
	"HEARTBEAT",
	"CHANNEL_CREATE",
	"CHANNEL_ANSWER",
	"CHANNEL_BRIDGE",
	"CHANNEL_UNBRIDGE",
	"CHANNEL_HANGUP_COMPLETE",
	"CHANNEL_DESTROY",
	"CHANNEL_EXECUTE_COMPLETE",
	"CHANNEL_PARK",
	"CHANNEL_UNPARK",
	"PLAYBACK_STOP",
	"DTMF",
	"BACKGROUND_JOB",
	"CUSTOM",
	"sofia::register",
	"sofia::unregister",
	"sofia::expire",
}

type Stats struct {
	Name                      string    `json:"name"`
	Addr                      string    `json:"addr"`
	Connected                 bool      `json:"connected"`
	WriterCount               int       `json:"writer_count"`
	LastEventAt               time.Time `json:"last_event_at"`
	LastEventBeforeDisconnect time.Time `json:"last_event_before_disconnect"`
	ConnectedAt               time.Time `json:"connected_at"`
	DisconnectedAt            time.Time `json:"disconnected_at"`
	ReconnectCount            int64     `json:"reconnect_count"`
}

type Client struct {
	opts Options

	ctx    context.Context
	cancel context.CancelFunc

	events chan *Event
	writer chan *connection

	mutex     sync.RWMutex
	reader    *connection
	connected atomic.Bool

	lastEvent                 atomic.Int64
	lastHeartbeat             atomic.Int64
	lastEventBeforeDisconnect atomic.Int64
	connectedAt               atomic.Int64
	disconnectedAt            atomic.Int64
	reconnectCount            atomic.Int64
	writerCount               atomic.Int32
	durationHistograms        sync.Map

	reconnectMutex sync.Mutex
	reconnecting   bool

	reconnectHandlerMutex sync.RWMutex
	reconnectHandler      func()
	writerMutex           sync.Mutex
	goroutineMutex        sync.Mutex
	wg                    sync.WaitGroup
	commandWG             sync.WaitGroup

	closeOnce sync.Once
	closed    atomic.Bool
}

func NewClient(opts Options) *Client {
	opts = opts.withDefaults()
	client := &Client{
		opts:   opts,
		events: make(chan *Event, opts.EventBuffer),
		writer: make(chan *connection, opts.WriterPool),
	}
	labels := map[string]string{"node": opts.Name}
	metrics.GaugeFunc("esl_event_queue_depth", labels, func() int64 {
		return int64(len(client.events))
	})
	metrics.GaugeFunc("esl_writer_count", labels, func() int64 {
		return int64(client.writerCount.Load())
	})
	metrics.GaugeFunc("esl_connected", labels, func() int64 {
		if client.Connected() {
			return 1
		}
		return 0
	})
	metrics.GaugeFunc("esl_reconnect_count", labels, func() int64 {
		return client.reconnectCount.Load()
	})
	return client
}

func (c *Client) Name() string { return c.opts.Name }
func (c *Client) Addr() string { return c.opts.Addr }

func (c *Client) Events() <-chan *Event { return c.events }

func (c *Client) Start(ctx context.Context) error {
	if c.closed.Load() {
		return errors.New("esl client is closed")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	c.ctx, c.cancel = context.WithCancel(ctx)

	// 初始连接失败不阻塞服务启动；由重连循环继续尝试。
	if err := c.connectReader(); err != nil {
		c.opts.Logger.Warn("esl reader initial connect failed", "node", c.opts.Name, "addr", c.opts.Addr, "error", err)
		c.scheduleReconnect()
	}
	c.fillWriters()
	c.runAsync(c.writerMaintainLoop)
	if c.opts.HeartbeatTimeout > 0 {
		c.runAsync(c.heartbeatLoop)
	}
	c.runAsync(func() {
		<-c.ctx.Done()
		c.closeConnections()
	})
	return nil
}

// runAsync 负责在 Close 之前登记后台 goroutine，避免 WaitGroup 在 Add 和
// Wait 之间发生竞争。返回 false 表示客户端已经关闭，调用方应清理资源。
func (c *Client) runAsync(fn func()) bool {
	c.goroutineMutex.Lock()
	if c.closed.Load() {
		c.goroutineMutex.Unlock()
		return false
	}
	c.wg.Add(1)
	c.goroutineMutex.Unlock()

	go func() {
		defer c.wg.Done()
		fn()
	}()
	return true
}

func (c *Client) Connected() bool {
	return c.connected.Load()
}

func (c *Client) Stats() Stats {
	last := c.lastEvent.Load()
	var lastAt time.Time
	if last > 0 {
		lastAt = time.Unix(0, last)
	}
	beforeDisconnect := c.lastEventBeforeDisconnect.Load()
	var lastBeforeDisconnect time.Time
	if beforeDisconnect > 0 {
		lastBeforeDisconnect = time.Unix(0, beforeDisconnect)
	}
	connected := c.connectedAt.Load()
	var connectedAt time.Time
	if connected > 0 {
		connectedAt = time.Unix(0, connected)
	}
	disconnected := c.disconnectedAt.Load()
	var disconnectedAt time.Time
	if disconnected > 0 {
		disconnectedAt = time.Unix(0, disconnected)
	}
	return Stats{
		Name:                      c.opts.Name,
		Addr:                      c.opts.Addr,
		Connected:                 c.connected.Load(),
		WriterCount:               int(c.writerCount.Load()),
		LastEventAt:               lastAt,
		LastEventBeforeDisconnect: lastBeforeDisconnect,
		ConnectedAt:               connectedAt,
		DisconnectedAt:            disconnectedAt,
		ReconnectCount:            c.reconnectCount.Load(),
	}
}

// SetReconnectHandler installs a callback invoked after the reader
// reconnects. It is not called for the initial connection. NodeManager uses
// this to notify the application so runtime registration state can be
// reconciled with FreeSWITCH.
func (c *Client) SetReconnectHandler(fn func()) {
	if c == nil {
		return
	}
	c.reconnectHandlerMutex.Lock()
	c.reconnectHandler = fn
	c.reconnectHandlerMutex.Unlock()
}

func (c *Client) notifyReconnect() {
	c.reconnectHandlerMutex.RLock()
	fn := c.reconnectHandler
	c.reconnectHandlerMutex.RUnlock()
	if fn != nil {
		fn()
	}
}

func (c *Client) connectReader() error {
	dialCtx, cancel := context.WithTimeout(c.ctx, 5*time.Second)
	defer cancel()

	conn, err := dialConnection(dialCtx, c.opts.Addr, 5*time.Second)
	if err != nil {
		return err
	}
	if err = conn.auth(dialCtx, c.opts.Password); err != nil {
		_ = conn.close()
		return err
	}
	if conn.conn != nil {
		c.opts.Logger.Debug("esl reader connected socket", "node", c.opts.Name, "local", conn.conn.LocalAddr().String())
	}
	cmd := "event plain " + strings.Join(defaultSubscriptions, " ")
	msg, err := conn.sendRecv(dialCtx, cmd)
	if err != nil {
		_ = conn.close()
		return err
	}
	if !msg.isOK() {
		_ = conn.close()
		return fmt.Errorf("event subscription failed: %s", msg.header.Get("Reply-Text"))
	}

	c.mutex.Lock()
	if c.closed.Load() {
		c.mutex.Unlock()
		_ = conn.close()
		return errors.New("esl client is closed")
	}
	old := c.reader
	c.reader = conn
	c.connected.Store(true)
	c.connectedAt.Store(time.Now().UnixNano())
	c.lastEvent.Store(time.Now().UnixNano())
	// A new reader must not inherit the previous connection's heartbeat
	// timestamp, or the watchdog would reconnect immediately until the first
	// HEARTBEAT arrives.
	c.lastHeartbeat.Store(0)
	c.mutex.Unlock()
	if old != nil {
		_ = old.close()
	}
	c.opts.Logger.Info("esl reader connected", "node", c.opts.Name, "addr", c.opts.Addr)
	if c.writerCount.Load() < int32(c.opts.WriterPool) {
		c.runAsync(c.fillWriters)
	}

	if !c.runAsync(func() { c.readLoop(conn) }) {
		_ = conn.close()
	}
	return nil
}

func (c *Client) readLoop(conn *connection) {
	defer c.readerDown(conn)

	for {
		msg, err := readMessage(conn.reader)
		if err != nil {
			if !c.closed.Load() && c.ctx.Err() == nil {
				c.opts.Logger.Warn("esl reader read failed", "node", c.opts.Name, "error", err)
			}
			return
		}
		switch msg.contentType() {
		case ContentTypeDisconnected:
			return
		case ContentTypeEventPlain:
			event := parsePlainEvent(msg.body)
			event.Node = c.opts.Name
			event.ReceivedAt = time.Now()
			now := event.ReceivedAt.UnixNano()
			c.lastEvent.Store(now)
			if event.Name() == "HEARTBEAT" {
				c.lastHeartbeat.Store(now)
			}
			select {
			case c.events <- event:
			case <-c.ctx.Done():
				return
			}
		case ContentTypeEventJSON:
			// 当前只订阅 plain event；收到 JSON 事件时忽略并记录。
			c.opts.Logger.Warn("esl json event ignored", "node", c.opts.Name)
		case ContentTypeCommandReply, ContentTypeAPIResponse:
			// reader 上的订阅/控制回复，正常读取即可。
		default:
			c.opts.Logger.Debug("esl reader unknown message", "node", c.opts.Name, "content_type", msg.contentType())
		}
	}
}

func (c *Client) readerDown(conn *connection) {
	c.mutex.Lock()
	if c.reader != conn {
		c.mutex.Unlock()
		_ = conn.close()
		return
	}
	c.reader = nil
	c.connected.Store(false)
	c.disconnectedAt.Store(time.Now().UnixNano())
	if last := c.lastEvent.Load(); last > 0 {
		c.lastEventBeforeDisconnect.Store(last)
	}
	c.mutex.Unlock()
	_ = conn.close()
	if c.closed.Load() || c.ctx.Err() != nil {
		return
	}
	c.opts.Logger.Warn("esl reader disconnected", "node", c.opts.Name)
	c.resetWriters()
	c.runAsync(c.fillWriters)
	c.scheduleReconnect()
}

func (c *Client) scheduleReconnect() {
	c.reconnectMutex.Lock()
	if c.reconnecting {
		c.reconnectMutex.Unlock()
		return
	}
	c.reconnecting = true
	c.reconnectMutex.Unlock()

	c.runAsync(func() {
		defer func() {
			c.reconnectMutex.Lock()
			c.reconnecting = false
			c.reconnectMutex.Unlock()
		}()

		delay := c.opts.ReconnectMin
		for {
			select {
			case <-c.ctx.Done():
				return
			case <-time.After(delay):
			}

			if err := c.connectReader(); err == nil {
				c.reconnectCount.Add(1)
				c.opts.Logger.Info("esl reader reconnected", "node", c.opts.Name)
				c.notifyReconnect()
				return
			} else {
				c.opts.Logger.Warn("esl reconnect failed", "node", c.opts.Name, "delay", delay, "error", err)
			}
			delay *= 2
			if delay > c.opts.ReconnectMax {
				delay = c.opts.ReconnectMax
			}
		}
	})
}

func (c *Client) fillWriters() {
	c.writerMutex.Lock()
	defer c.writerMutex.Unlock()
	for c.writerCount.Load() < int32(c.opts.WriterPool) {
		if c.closed.Load() || c.ctx.Err() != nil {
			return
		}
		if err := c.addWriter(); err != nil {
			c.opts.Logger.Warn("esl writer connect failed", "node", c.opts.Name, "error", err)
			return
		}
	}
}

func (c *Client) resetWriters() {
	c.writerMutex.Lock()
	defer c.writerMutex.Unlock()
	for {
		select {
		case conn := <-c.writer:
			_ = conn.close()
			c.writerCount.Add(-1)
		default:
			if c.writerCount.Load() < 0 {
				c.writerCount.Store(0)
			}
			return
		}
	}
}

// addWriter must be called while writerMutex is held.
func (c *Client) addWriter() error {
	dialCtx, cancel := context.WithTimeout(c.ctx, 5*time.Second)
	defer cancel()
	conn, err := dialConnection(dialCtx, c.opts.Addr, 5*time.Second)
	if err != nil {
		return err
	}
	if err = conn.auth(dialCtx, c.opts.Password); err != nil {
		_ = conn.close()
		return err
	}
	if conn.conn != nil {
		c.opts.Logger.Debug("esl writer connected socket", "node", c.opts.Name, "local", conn.conn.LocalAddr().String())
	}
	if c.closed.Load() {
		_ = conn.close()
		return errors.New("esl client is closed")
	}
	select {
	case c.writer <- conn:
		c.writerCount.Add(1)
		return nil
	case <-c.ctx.Done():
		_ = conn.close()
		return c.ctx.Err()
	default:
		_ = conn.close()
		return errors.New("writer pool is full")
	}
}

func (c *Client) writerMaintainLoop() {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-ticker.C:
			c.fillWriters()
		}
	}
}

// heartbeatLoop detects a half-open reader connection. A dead TCP peer may
// never produce a read error, so rely on FreeSWITCH HEARTBEAT events as the
// liveness signal. Using HEARTBEAT (rather than any event) keeps a busy event
// pipeline from being mistaken for a dead node.
func (c *Client) heartbeatLoop() {
	interval := c.opts.HeartbeatTimeout / 3
	if interval <= 0 {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-ticker.C:
			if !c.Connected() {
				continue
			}
			last := c.lastHeartbeat.Load()
			if last <= 0 {
				// Some proxies suppress HEARTBEAT; fall back to any event until
				// the first heartbeat arrives.
				last = c.lastEvent.Load()
			}
			if last <= 0 {
				continue
			}
			if time.Since(time.Unix(0, last)) <= c.opts.HeartbeatTimeout {
				continue
			}
			c.opts.Logger.Warn("esl heartbeat timeout, reconnecting",
				"node", c.opts.Name, "timeout", c.opts.HeartbeatTimeout)
			c.forceReaderReconnect()
		}
	}
}

func (c *Client) forceReaderReconnect() {
	c.mutex.RLock()
	conn := c.reader
	c.mutex.RUnlock()
	if conn != nil {
		_ = conn.close()
	}
}

func (c *Client) acquireWriter(ctx context.Context) (*connection, error) {
	select {
	case conn := <-c.writer:
		return conn, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.ctx.Done():
		return nil, c.ctx.Err()
	}
}

func (c *Client) releaseWriter(conn *connection) {
	if conn == nil {
		return
	}
	if c.closed.Load() {
		_ = conn.close()
		c.writerCount.Add(-1)
		return
	}
	select {
	case c.writer <- conn:
	default:
		c.opts.Logger.Warn("esl writer pool full, closing connection", "node", c.opts.Name)
		_ = conn.close()
		c.writerCount.Add(-1)
	}
}

func (c *Client) discardWriter(conn *connection) {
	if conn == nil {
		return
	}
	_ = conn.close()
	c.writerCount.Add(-1)
}

func (c *Client) commandContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= c.opts.CommandTimeout {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, c.opts.CommandTimeout)
}

func (c *Client) beginCommand() bool {
	c.goroutineMutex.Lock()
	defer c.goroutineMutex.Unlock()
	if c.closed.Load() {
		return false
	}
	c.commandWG.Add(1)
	return true
}

// API 执行 FreeSWITCH api 命令，command 不包含 "api " 前缀。
func (c *Client) API(ctx context.Context, command string) (string, error) {
	return c.apiWithTimeout(ctx, c.opts.CommandTimeout, command)
}

// APIWithTimeout runs one API command with a caller-provided timeout. It is
// used for slow administrative commands such as reloadxml and sofia rescan.
func (c *Client) APIWithTimeout(ctx context.Context, timeout time.Duration, command string) (string, error) {
	if timeout <= 0 {
		timeout = c.opts.CommandTimeout
	}
	return c.apiWithTimeout(ctx, timeout, command)
}

func (c *Client) apiWithTimeout(ctx context.Context, timeout time.Duration, command string) (result string, retErr error) {
	started := time.Now()
	defer func() { c.observeCommand("api:"+commandVerb(command), started, retErr) }()
	if c.ctx == nil {
		return "", errors.New("esl client not started")
	}
	if !c.beginCommand() {
		return "", errors.New("esl client is closed")
	}
	defer c.commandWG.Done()
	cmdCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	conn, err := c.acquireWriter(cmdCtx)
	if err != nil {
		return "", err
	}
	msg, err := conn.sendRecv(cmdCtx, "api "+strings.TrimSpace(command))
	if err != nil {
		c.discardWriter(conn)
		return "", err
	}
	c.releaseWriter(conn)
	if msg.contentType() == ContentTypeAPIResponse {
		body := string(msg.body)
		if after, ok := strings.CutPrefix(body, "-ERR"); ok {
			return body, errors.New(strings.TrimSpace(after))
		}
		return body, nil
	}
	if !msg.isOK() {
		return "", msg.replyError()
	}
	return string(msg.body), nil
}

// BGAPI 执行 FreeSWITCH bgapi 命令，返回 Job-UUID（如果有）或回复文本。
func (c *Client) BGAPI(ctx context.Context, command string) (result string, retErr error) {
	started := time.Now()
	defer func() { c.observeCommand("bgapi:"+commandVerb(command), started, retErr) }()
	if c.ctx == nil {
		return "", errors.New("esl client not started")
	}
	if !c.beginCommand() {
		return "", errors.New("esl client is closed")
	}
	defer c.commandWG.Done()
	cmdCtx, cancel := c.commandContext(ctx)
	defer cancel()

	conn, err := c.acquireWriter(cmdCtx)
	if err != nil {
		return "", err
	}
	if conn.conn != nil {
		c.opts.Logger.Debug("bgapi send",
			"node", c.opts.Name,
			"local", conn.conn.LocalAddr().String(),
			"remote", conn.conn.RemoteAddr().String(),
			"length", len(command),
			"command", command,
		)
	}
	msg, err := conn.sendRecv(cmdCtx, "bgapi "+strings.TrimSpace(command))
	if err != nil {
		c.discardWriter(conn)
		return "", err
	}
	c.releaseWriter(conn)
	if !msg.isOK() {
		return "", msg.replyError()
	}
	if job := msg.header.Get("Job-UUID"); job != "" {
		return job, nil
	}
	return msg.header.Get("Reply-Text"), nil
}

func (c *Client) Execute(ctx context.Context, uuid, application, args string) (retErr error) {
	started := time.Now()
	defer func() { c.observeCommand("execute:"+commandVerb(application), started, retErr) }()
	if c.ctx == nil {
		return errors.New("esl client not started")
	}
	if !c.beginCommand() {
		return errors.New("esl client is closed")
	}
	defer c.commandWG.Done()
	cmdCtx, cancel := c.commandContext(ctx)
	defer cancel()

	headers := map[string]string{
		"call-command":     "execute",
		"execute-app-name": application,
	}
	if args != "" {
		headers["execute-app-arg"] = args
	}
	conn, err := c.acquireWriter(cmdCtx)
	if err != nil {
		return err
	}
	msg, err := conn.sendMsg(cmdCtx, uuid, headers)
	if err != nil {
		c.discardWriter(conn)
		return err
	}
	c.releaseWriter(conn)
	if !msg.isOK() {
		return msg.replyError()
	}
	return nil
}

func (c *Client) Hangup(ctx context.Context, uuid, cause string) (retErr error) {
	started := time.Now()
	defer func() { c.observeCommand("hangup", started, retErr) }()
	if c.ctx == nil {
		return errors.New("esl client not started")
	}
	if !c.beginCommand() {
		return errors.New("esl client is closed")
	}
	defer c.commandWG.Done()
	cmdCtx, cancel := c.commandContext(ctx)
	defer cancel()

	headers := map[string]string{"call-command": "hangup"}
	if cause != "" {
		headers["hangup-cause"] = cause
	}
	conn, err := c.acquireWriter(cmdCtx)
	if err != nil {
		return err
	}
	msg, err := conn.sendMsg(cmdCtx, uuid, headers)
	if err != nil {
		c.discardWriter(conn)
		return err
	}
	c.releaseWriter(conn)
	if !msg.isOK() {
		return msg.replyError()
	}
	return nil
}

func (c *Client) observeCommand(command string, started time.Time, err error) {
	result := "ok"
	if err != nil {
		result = "error"
		if errors.Is(err, context.DeadlineExceeded) {
			result = "timeout"
		}
	}
	c.commandHistogram(command, result).ObserveDuration(time.Since(started))
}

func (c *Client) commandHistogram(command, result string) *metrics.Histogram {
	key := command + "\x00" + result
	if cached, ok := c.durationHistograms.Load(key); ok {
		return cached.(*metrics.Histogram)
	}
	h := metrics.HistogramSeries("esl_command_duration_seconds", map[string]string{
		"node":    c.opts.Name,
		"command": command,
		"result":  result,
	}, nil)
	actual, _ := c.durationHistograms.LoadOrStore(key, h)
	return actual.(*metrics.Histogram)
}

func commandVerb(raw string) string {
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return "unknown"
	}
	verb := strings.ToLower(fields[0])
	if len(verb) > 32 {
		verb = verb[:32]
	}
	return verb
}

func (c *Client) closeConnections() {
	c.mutex.Lock()
	reader := c.reader
	c.reader = nil
	c.connected.Store(false)
	c.mutex.Unlock()
	if reader != nil {
		_ = reader.close()
	}
	for {
		select {
		case conn := <-c.writer:
			_ = conn.close()
			c.writerCount.Add(-1)
		default:
			return
		}
	}
}

func (c *Client) Close() error {
	var err error
	c.closeOnce.Do(func() {
		c.goroutineMutex.Lock()
		c.closed.Store(true)
		c.goroutineMutex.Unlock()
		if c.cancel != nil {
			c.cancel()
		}
		c.closeConnections()
		c.commandWG.Wait()
		c.wg.Wait()
		// fillWriters/reconnect may have completed a dial while the first
		// drain was running. Drain once more after all internal goroutines stop.
		c.closeConnections()
	})
	return err
}
