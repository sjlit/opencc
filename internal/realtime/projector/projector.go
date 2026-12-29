package projector

import (
	"sort"
	"sync"
)

// refreshSignal coalesces refresh requests. It never blocks the producer: a
// burst of notifications collapses into one pending bit/domain set.
type refreshSignal struct {
	mu      sync.Mutex
	all     bool
	domains map[string]struct{}
	wake    chan struct{}
}

func newRefreshSignal() *refreshSignal {
	return &refreshSignal{
		domains: make(map[string]struct{}),
		wake:    make(chan struct{}, 1),
	}
}

func (s *refreshSignal) notify(domain string) {
	if s == nil {
		return
	}
	domain = normalizeDomain(domain)
	s.mu.Lock()
	if domain == "" {
		s.all = true
	} else {
		s.domains[domain] = struct{}{}
	}
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *refreshSignal) notifyAll() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.all = true
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *refreshSignal) take(configured []string) (all bool, domains []string) {
	if s == nil {
		return false, nil
	}
	s.mu.Lock()
	all = s.all
	s.all = false
	if all {
		domains = append([]string(nil), configured...)
		s.domains = make(map[string]struct{})
	} else {
		domains = make([]string, 0, len(s.domains))
		for domain := range s.domains {
			domains = append(domains, domain)
		}
		s.domains = make(map[string]struct{})
	}
	s.mu.Unlock()
	sort.Strings(domains)
	return all, domains
}

func (s *refreshSignal) wait() <-chan struct{} {
	if s == nil {
		return nil
	}
	return s.wake
}
