package channelquery

import (
	"context"
	"log/slog"
	"time"

	"github.com/sjlit/opencc/internal/esl"
)

// ChannelClient is the narrow ESL client surface needed to list live channels
// on a node.
type ChannelClient interface {
	Connected() bool
	Channels(ctx context.Context) ([]esl.ChannelInfo, error)
}

// NodeLookup resolves a node name to its channel client.
type NodeLookup interface {
	Node(name string) (ChannelClient, bool)
}

// NodeManagerLookup adapts esl.NodeManager to NodeLookup.
type NodeManagerLookup struct {
	Nodes *esl.NodeManager
}

func (l NodeManagerLookup) Node(name string) (ChannelClient, bool) {
	if l.Nodes == nil {
		return nil, false
	}
	client, ok := l.Nodes.Get(name)
	if !ok || client == nil {
		return nil, false
	}
	return client, true
}

// Lister adapts ESL nodes to the CDR janitor's channel listing port. It
// reports ok=false for unknown, disconnected, or unresponsive nodes so the
// janitor never treats a failed channel listing as "no channels".
type Lister struct {
	nodes   NodeLookup
	logger  *slog.Logger
	timeout time.Duration
}

func New(nodes NodeLookup, logger *slog.Logger, timeout time.Duration) *Lister {
	return &Lister{nodes: nodes, logger: logger, timeout: timeout}
}

func (l Lister) Channels(ctx context.Context, node string) ([]string, bool) {
	if l.nodes == nil {
		return nil, false
	}
	client, ok := l.nodes.Node(node)
	if !ok || client == nil || !client.Connected() {
		return nil, false
	}
	timeout := l.timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	if ctx == nil {
		ctx = context.Background()
	}
	queryCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	channels, err := client.Channels(queryCtx)
	if err != nil {
		if l.logger != nil {
			l.logger.Warn("cdr janitor channel listing failed", "node", node, "error", err)
		}
		return nil, false
	}
	uuids := make([]string, 0, len(channels)*2)
	for _, channel := range channels {
		if channel.UUID != "" {
			uuids = append(uuids, channel.UUID)
		}
		if channel.CallUUID != "" && channel.CallUUID != channel.UUID {
			uuids = append(uuids, channel.CallUUID)
		}
	}
	return uuids, true
}
