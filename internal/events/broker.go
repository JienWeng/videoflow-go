package events

import (
	"encoding/json"
	"fmt"
	"sync"
)

type Broker struct {
	mu          sync.RWMutex
	subscribers map[chan string]string
}

func NewBroker() *Broker {
	return &Broker{
		subscribers: make(map[chan string]string),
	}
}

func (b *Broker) Subscribe() chan string {
	return b.SubscribeProject("")
}

func (b *Broker) SubscribeProject(projectID string) chan string {
	b.mu.Lock()
	defer b.mu.Unlock()

	ch := make(chan string, 256)
	b.subscribers[ch] = projectID
	return ch
}

func (b *Broker) Unsubscribe(ch chan string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	delete(b.subscribers, ch)
	close(ch)
}

func (b *Broker) Publish(event interface{}) {
	b.mu.RLock()
	defer b.mu.RUnlock()

	payload, err := json.Marshal(event)
	if err != nil {
		return
	}
	var meta struct {
		ProjectID string `json:"project_id"`
	}
	_ = json.Unmarshal(payload, &meta)
	msg := fmt.Sprintf("data: %s\n\n", string(payload))

	for ch, filter := range b.subscribers {
		if filter != "" && meta.ProjectID != "" && filter != meta.ProjectID {
			continue
		}
		select {
		case ch <- msg:
		default:
			// If buffer is full, drop rather than blocking the publisher
		}
	}
}
