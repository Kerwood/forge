// Package broker fans out change notifications from the Kubernetes watcher to
// every open browser tab.
package broker

import "sync"

// Broker publishes keys (namespace/cluster name) of clusters that changed. The
// subscribers render the current state themselves, so a dropped message only
// matters until the next change, and slow tabs never block the watcher.
type Broker struct {
	mu   sync.Mutex
	subs map[chan string]struct{}
}

func New() *Broker {
	return &Broker{subs: map[chan string]struct{}{}}
}

func (b *Broker) Subscribe() chan string {
	ch := make(chan string, 64)
	b.mu.Lock()
	b.subs[ch] = struct{}{}
	b.mu.Unlock()
	return ch
}

func (b *Broker) Unsubscribe(ch chan string) {
	b.mu.Lock()
	delete(b.subs, ch)
	b.mu.Unlock()
}

func (b *Broker) Publish(key string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.subs {
		select {
		case ch <- key:
		default:
		}
	}
}
