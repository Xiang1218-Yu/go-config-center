package v6verify

import (
	"sync"
	"testing"

	"config-center/internal/notify"
)

func TestConcurrentPublishAndUnsubscribe(t *testing.T) {
	for round := 0; round < 250; round++ {
		hub := notify.NewHub()
		_, id := hub.Subscribe("demo", "prod")
		start := make(chan struct{})
		var wg sync.WaitGroup
		panicCh := make(chan any, 1)

		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			defer func() {
				if recovered := recover(); recovered != nil {
					panicCh <- recovered
				}
			}()
			hub.Publish("demo", "prod", 1, []string{"feature"})
		}()

		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			hub.Unsubscribe(id)
		}()

		close(start)
		wg.Wait()
		select {
		case recovered := <-panicCh:
			t.Fatalf("publish/unsubscribe panicked: %v", recovered)
		default:
		}
	}
}
