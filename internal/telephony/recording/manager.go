// Package recording records agent conversations through FreeSWITCH
// uuid_record. It intentionally stores only the recording ID in call state;
// file metadata and retention are external concerns.
package recording

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/google/uuid"

	"github.com/sjlit/opencc/internal/esl"
)

const (
	commandBuffer  = 256
	commandTimeout = 5 * time.Second
)

type Options struct {
	Enabled bool
	Root    string
	// OnRecording is called after uuid_record start succeeds. It lets the
	// application persist recording_id even if the Call actor has already
	// written its final CDR snapshot.
	OnRecording func(CallKey, string, string)
}

type commandKind int

const (
	commandStart commandKind = iota + 1
	commandStop
)

type command struct {
	kind        commandKind
	key         CallKey
	agentLeg    string
	callerLeg   string
	recordingID string
	path        string
}

type session struct {
	key         CallKey
	agentLeg    string
	callerLeg   string
	recordingID string
	path        string
}

// Manager is a CallEventSink. It starts one recording per bridged agent
// conversation and stops it when the bridge ends or the agent leg hangs up.
type Manager struct {
	calls  *CallManager
	nodes  *esl.NodeManager
	logger *slog.Logger
	opts   Options

	commands chan command
	stop     chan struct{}
	done     chan struct{}

	mutex    sync.Mutex
	sessions map[LegKey]*session
	closed   bool
	stopOnce sync.Once
}

func NewManager(calls *CallManager, nodes *esl.NodeManager, logger *slog.Logger, opts ...Options) *Manager {
	if logger == nil {
		logger = slog.Default()
	}
	options := Options{}
	if len(opts) > 0 {
		options = opts[0]
	}
	if options.Enabled && strings.TrimSpace(options.Root) == "" {
		logger.Warn("recording disabled: root is empty")
		options.Enabled = false
	}
	m := &Manager{
		calls:    calls,
		nodes:    nodes,
		logger:   logger,
		opts:     options,
		sessions: make(map[LegKey]*session),
	}
	if m.opts.Enabled {
		m.commands = make(chan command, commandBuffer)
		m.stop = make(chan struct{})
		m.done = make(chan struct{})
		go m.run()
	}
	return m
}

func (m *Manager) CallEvent(key CallKey, event *esl.Event) {
	if m == nil || !m.opts.Enabled || event == nil {
		return
	}
	m.mutex.Lock()
	closed := m.closed
	m.mutex.Unlock()
	if closed {
		return
	}
	switch event.Name() {
	case "CHANNEL_BRIDGE":
		m.handleBridge(key, event)
	case "CHANNEL_UNBRIDGE":
		m.stopLegs(key, bridgeLegIDs(event))
	case "CHANNEL_HANGUP_COMPLETE", "CHANNEL_DESTROY":
		m.stopLegs(key, []string{event.UniqueID()})
	}
}

func (m *Manager) CallClosed(key CallKey) {
	if m == nil || !m.opts.Enabled {
		return
	}
	m.mutex.Lock()
	if m.closed {
		m.mutex.Unlock()
		return
	}
	var stopping []*session
	for legKey, item := range m.sessions {
		if item.key != key {
			continue
		}
		stopping = append(stopping, item)
		delete(m.sessions, legKey)
	}
	m.mutex.Unlock()
	for _, item := range stopping {
		m.enqueueStop(item)
	}
}

func (m *Manager) handleBridge(key CallKey, event *esl.Event) {
	if m.calls == nil {
		return
	}
	call, ok := m.calls.Get(key)
	if !ok {
		return
	}
	info := call.Snapshot()
	if strings.TrimSpace(event.Get("variable_cc_scene")) == "monitor" {
		return
	}
	legs := bridgeLegIDs(event)
	if len(legs) < 2 {
		return
	}
	selfID := event.UniqueID()
	selfRole := strings.TrimSpace(event.Get("variable_cc_leg_role"))
	selfDeviceNumber := strings.TrimSpace(event.Get("variable_cc_device_number"))
	agentLeg := ""
	callerLeg := ""
	switch {
	case selfRole == "supervisor":
		return
	case isAgentRole(selfRole, selfDeviceNumber) && selfID != "":
		agentLeg = selfID
		for _, id := range legs {
			if id != selfID {
				callerLeg = id
				break
			}
		}
	case selfRole == "caller":
		// The agent leg emits its own bridge event; handling it there avoids
		// racing the Call actor and reading an incomplete snapshot.
		return
	default:
		seen := make(map[string]struct{}, len(legs))
		for _, id := range legs {
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			leg := findLeg(info.Legs, id)
			if leg == nil {
				continue
			}
			if leg.LegRole == "supervisor" {
				return
			}
			if isAgentLeg(*leg) && agentLeg == "" {
				agentLeg = leg.LegID
				continue
			}
			if leg.LegID != agentLeg && callerLeg == "" {
				callerLeg = leg.LegID
			}
		}
	}
	if agentLeg == "" || callerLeg == "" || agentLeg == callerLeg {
		return
	}

	agentKey := LegKey{Node: key.Node, ID: agentLeg}
	m.mutex.Lock()
	if m.closed {
		m.mutex.Unlock()
		return
	}
	if _, exists := m.sessions[agentKey]; exists {
		m.mutex.Unlock()
		return
	}
	for _, existing := range m.sessions {
		if existing.key == key &&
			(existing.agentLeg == callerLeg || existing.callerLeg == agentLeg) {
			m.mutex.Unlock()
			return
		}
	}
	recordingID := uuid.NewString()
	domain := info.Domain
	if domain == "" {
		domain = event.Get("variable_cc_domain")
	}
	path := m.recordingPath(domain, key, recordingID)
	item := &session{
		key:         key,
		agentLeg:    agentLeg,
		callerLeg:   callerLeg,
		recordingID: recordingID,
		path:        path,
	}
	m.sessions[agentKey] = item
	m.mutex.Unlock()

	if !m.enqueue(command{
		kind:        commandStart,
		key:         key,
		agentLeg:    agentLeg,
		callerLeg:   callerLeg,
		recordingID: recordingID,
		path:        path,
	}) {
		m.mutex.Lock()
		if m.sessions[agentKey] == item {
			delete(m.sessions, agentKey)
		}
		m.mutex.Unlock()
	}
}

func (m *Manager) stopLegs(key CallKey, legIDs []string) {
	if m == nil || len(legIDs) == 0 {
		return
	}
	wanted := make(map[string]struct{}, len(legIDs))
	for _, id := range legIDs {
		if id != "" {
			wanted[id] = struct{}{}
		}
	}
	m.mutex.Lock()
	var stopping []*session
	for legKey, item := range m.sessions {
		if item.key != key {
			continue
		}
		_, agentMatch := wanted[item.agentLeg]
		_, callerMatch := wanted[item.callerLeg]
		if !agentMatch && !callerMatch {
			continue
		}
		stopping = append(stopping, item)
		delete(m.sessions, legKey)
	}
	m.mutex.Unlock()
	for _, item := range stopping {
		m.enqueueStop(item)
	}
}

func (m *Manager) enqueueStop(item *session) {
	if item == nil {
		return
	}
	m.enqueue(command{
		kind:      commandStop,
		key:       item.key,
		agentLeg:  item.agentLeg,
		callerLeg: item.callerLeg,
		path:      item.path,
	})
}

func (m *Manager) enqueue(cmd command) bool {
	if m.commands == nil {
		return false
	}
	select {
	case m.commands <- cmd:
		return true
	default:
		m.logger.Warn("recording command queue full",
			"call_id", cmd.key.ID, "agent_leg", cmd.agentLeg, "kind", cmd.kind)
		return false
	}
}

func (m *Manager) run() {
	defer close(m.done)
	for {
		select {
		case <-m.stop:
			for {
				select {
				case cmd := <-m.commands:
					m.execute(cmd)
				default:
					return
				}
			}
		case cmd := <-m.commands:
			m.execute(cmd)
		}
	}
}

func (m *Manager) execute(cmd command) {
	switch cmd.kind {
	case commandStart:
		m.mutex.Lock()
		closed := m.closed
		m.mutex.Unlock()
		if closed {
			return
		}
		if err := m.start(cmd); err != nil {
			m.logger.Warn("recording start failed",
				"call_id", cmd.key.ID, "agent_leg", cmd.agentLeg, "error", err)
			m.mutex.Lock()
			key := LegKey{Node: cmd.key.Node, ID: cmd.agentLeg}
			if item := m.sessions[key]; item != nil && item.recordingID == cmd.recordingID {
				delete(m.sessions, key)
			}
			m.mutex.Unlock()
			return
		}
		m.attachRecording(cmd)
	case commandStop:
		if err := m.stopRecording(cmd); err != nil {
			m.logger.Debug("recording stop failed",
				"call_id", cmd.key.ID, "agent_leg", cmd.agentLeg, "error", err)
		}
	}
}

func (m *Manager) start(cmd command) error {
	node, ok := m.nodes.Get(cmd.key.Node)
	if !ok || !node.Connected() {
		return fmt.Errorf("node %s is unavailable", cmd.key.Node)
	}
	if err := os.MkdirAll(filepath.Dir(cmd.path), 0o755); err != nil {
		return fmt.Errorf("create recording directory: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	_, err := node.API(ctx, "uuid_record "+cmd.callerLeg+" start "+quotePath(cmd.path))
	if err != nil {
		return fmt.Errorf("uuid_record start: %w", err)
	}
	return nil
}

func (m *Manager) stopRecording(cmd command) error {
	node, ok := m.nodes.Get(cmd.key.Node)
	if !ok || !node.Connected() {
		return fmt.Errorf("node %s is unavailable", cmd.key.Node)
	}
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	_, err := node.API(ctx, "uuid_record "+cmd.callerLeg+" stop "+quotePath(cmd.path))
	if err != nil {
		return fmt.Errorf("uuid_record stop: %w", err)
	}
	return nil
}

func (m *Manager) attachRecording(cmd command) {
	if m.calls != nil {
		if call, ok := m.calls.Get(cmd.key); ok {
			if err := call.SetRecording(cmd.agentLeg, cmd.recordingID); err != nil {
				m.logger.Debug("attach recording id failed",
					"call_id", cmd.key.ID, "agent_leg", cmd.agentLeg, "error", err)
			}
		}
	}
	if m.opts.OnRecording != nil {
		m.opts.OnRecording(cmd.key, cmd.agentLeg, cmd.recordingID)
	}
}

func (m *Manager) recordingPath(domain string, key CallKey, recordingID string) string {
	date := time.Now().UTC().Format("20060102")
	return filepath.Join(
		m.opts.Root,
		safePathComponent(domain),
		safePathComponent(key.Node),
		date,
		safePathComponent(key.ID),
		recordingID+".wav",
	)
}

func findLeg(legs []LegInfo, id string) *LegInfo {
	for i := range legs {
		if legs[i].LegID == id {
			return &legs[i]
		}
	}
	return nil
}

func isAgentLeg(leg LegInfo) bool {
	return isAgentRole(leg.LegRole, leg.DeviceNumber)
}

func isAgentRole(role, deviceNumber string) bool {
	if deviceNumber == "" || role == "supervisor" {
		return false
	}
	return role == "agent"
}

func bridgeLegIDs(event *esl.Event) []string {
	ids := make([]string, 0, 3)
	for _, id := range []string{
		event.UniqueID(),
		event.Get("Bridge-A-Unique-ID"),
		event.Get("Bridge-B-Unique-ID"),
	} {
		if id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

func safePathComponent(raw string) string {
	raw = strings.TrimSpace(raw)
	var builder strings.Builder
	for _, r := range raw {
		switch {
		case unicode.IsLetter(r), unicode.IsDigit(r), r == '-', r == '_', r == '.':
			builder.WriteRune(r)
		default:
			builder.WriteByte('_')
		}
	}
	value := builder.String()
	if value == "" || value == "." || value == ".." {
		return "unknown"
	}
	return value
}

func quotePath(path string) string {
	path = strings.ReplaceAll(path, "\"", "")
	path = strings.ReplaceAll(path, "\r", "")
	path = strings.ReplaceAll(path, "\n", "")
	return "\"" + path + "\""
}

// Close stops all active recordings and waits for the worker. It must run
// while the ESL nodes are still connected.
func (m *Manager) Close() {
	if m == nil || !m.opts.Enabled {
		return
	}
	m.stopOnce.Do(func() {
		m.mutex.Lock()
		m.closed = true
		m.mutex.Unlock()
		close(m.stop)
	})
	<-m.done

	m.mutex.Lock()
	stopping := make([]*session, 0, len(m.sessions))
	for _, item := range m.sessions {
		stopping = append(stopping, item)
	}
	m.sessions = make(map[LegKey]*session)
	m.mutex.Unlock()
	for _, item := range stopping {
		_ = m.stopRecording(command{
			kind:      commandStop,
			key:       item.key,
			agentLeg:  item.agentLeg,
			callerLeg: item.callerLeg,
			path:      item.path,
		})
	}
}
