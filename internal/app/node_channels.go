package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/sjlit/opencc/internal/esl"
)

// nodeChannels adapts esl.NodeManager to cdr.ChannelLister. It reports ok=false
// for unknown, disconnected, or unresponsive nodes so the janitor never treats
// a failed channel listing as "no channels".
type nodeChannels struct {
	nodes   *esl.NodeManager
	logger  *slog.Logger
	timeout time.Duration
}

func (n nodeChannels) Channels(ctx context.Context, node string) ([]string, bool) {
	if n.nodes == nil {
		return nil, false
	}
	client, ok := n.nodes.Get(node)
	if !ok || !client.Connected() {
		return nil, false
	}
	timeout := n.timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	queryCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	channels, err := client.Channels(queryCtx)
	if err != nil {
		if n.logger != nil {
			n.logger.Warn("cdr janitor channel listing failed", "node", node, "error", err)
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
