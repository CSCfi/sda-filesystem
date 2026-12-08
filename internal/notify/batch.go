package notify

import (
	"sync"
	"time"

	"sda-filesystem/internal/logs"
)

var (
	// batchSize keeps requests well below maxRequestSize even with long object names
	batchSize = 10000
	// batchInterval is the longest time an uploaded object waits before it is sent
	batchInterval = 60 * time.Second
)

// Batcher collects objects uploaded to a bucket and sends them with Send() in batches, so that
// large exports neither send one request per object nor wait until the end to send everything.
// A batch is sent once it has batchSize objects or batchInterval has passed since its first object was added.
// Add() must not be called after Close().
type Batcher struct {
	bucket  string
	objects []string
	timer   *time.Timer
	mu      sync.Mutex     // When accessing objects array
	sending sync.WaitGroup // Batches being sent by the timer
}

// NewBatcher returns a Batcher for objects uploaded to `bucket`. Close() must be called once all objects have been added.
func NewBatcher(bucket string) *Batcher {
	return &Batcher{bucket: bucket}
}

// Add adds `obj` to the current batch. If the batch becomes full, it is sent before Add() returns.
func (b *Batcher) Add(obj string) {
	b.mu.Lock()
	b.objects = append(b.objects, obj)
	if len(b.objects) == 1 {
		b.timer = time.AfterFunc(batchInterval, b.flush)
	}
	if len(b.objects) < batchSize {
		b.mu.Unlock()

		return
	}
	objects := b.empty()
	b.mu.Unlock()

	b.send(objects)
}

// Close sends the remaining objects, and waits until batches sent by the timer have been sent,
// so that the caller can exit without losing notifications.
func (b *Batcher) Close() {
	b.mu.Lock()
	objects := b.empty()
	b.mu.Unlock()

	b.send(objects)
	b.sending.Wait()
}

// flush is called by the timer to send the current batch
func (b *Batcher) flush() {
	b.mu.Lock()
	if len(b.objects) == 0 {
		b.mu.Unlock()

		return
	}
	objects := b.empty()
	// Added while holding the lock so that Close() cannot be waiting yet
	b.sending.Add(1)
	b.mu.Unlock()

	defer b.sending.Done()
	b.send(objects)
}

// empty empties the current batch and returns its objects
func (b *Batcher) empty() []string {
	objects := b.objects
	b.objects = nil
	if b.timer != nil {
		b.timer.Stop()
		b.timer = nil
	}

	return objects
}

// send sends `objects` without holding the lock, since Send() may take a few seconds per socket
func (b *Batcher) send(objects []string) {
	if len(objects) == 0 {
		return
	}

	if err := Send(Request{Bucket: b.bucket, Objects: objects}); err != nil {
		logs.Warningf("Could not notify Data Gateway about the export: %w", err)
	}
}
