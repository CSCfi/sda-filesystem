package notify

import (
	"errors"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var errExpected = errors.New("expected error for test")

// setBatchDefaults changes batchSize and batchInterval for the duration of the test
func setBatchDefaults(t *testing.T, size int, interval time.Duration) {
	t.Helper()

	origSize, origInterval := batchSize, batchInterval
	batchSize, batchInterval = size, interval
	t.Cleanup(func() { batchSize, batchInterval = origSize, origInterval })
}

// sent records the requests given to Send()
type sent struct {
	sync.Mutex
	requests []Request
	ch       chan Request
}

// objects returns all the object names of each request
func (s *sent) objects() [][]string {
	s.Lock()
	defer s.Unlock()

	names := make([][]string, len(s.requests))
	for i, req := range s.requests {
		names[i] = append(names[i], req.Objects...)
	}

	return names
}

// mockSend replaces Send() for the duration of the test. Send() returns `err`.
func mockSend(t *testing.T, err error) *sent {
	t.Helper()

	s := &sent{ch: make(chan Request, 1000)}
	origSend := Send
	t.Cleanup(func() { Send = origSend })
	Send = func(req Request) error {
		s.Lock()
		s.requests = append(s.requests, req)
		s.Unlock()
		s.ch <- req

		return err
	}

	return s
}

func TestBatcher_Size(t *testing.T) {
	setBatchDefaults(t, 3, time.Hour)
	s := mockSend(t, nil)

	b := NewBatcher("bucket")
	for _, obj := range []string{"1", "2", "3", "4", "5", "6", "7"} {
		b.Add(obj)
	}

	expected := [][]string{{"1", "2", "3"}, {"4", "5", "6"}}
	if names := s.objects(); !slices.EqualFunc(names, expected, slices.Equal) {
		t.Errorf("Incorrect requests before Close()\nExpected=%v\nReceived=%v", expected, names)
	}

	b.Close()
	expected = append(expected, []string{"7"})
	if obj := s.objects(); !slices.EqualFunc(obj, expected, slices.Equal) {
		t.Errorf("Incorrect requests after Close()\nExpected=%v\nReceived=%v", expected, obj)
	}
	for _, req := range s.requests {
		if req.Bucket != "bucket" {
			t.Errorf("Incorrect bucket. Expected=bucket, received=%s", req.Bucket)
		}
	}
}

func TestBatcher_Interval(t *testing.T) {
	setBatchDefaults(t, 1000, 50*time.Millisecond)
	s := mockSend(t, nil)

	b := NewBatcher("bucket")
	b.Add("1")
	b.Add("2")

	// Objects should be sent without waiting for more objects or Close()
	select {
	case req := <-s.ch:
		if len(req.Objects) != 2 {
			t.Errorf("Request should have contained both objects, received %+v", req.Objects)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Batch was not sent after the interval")
	}

	// A new batch starts a new interval
	b.Add("3")
	select {
	case req := <-s.ch:
		if len(req.Objects) != 1 || req.Objects[0] != "3" {
			t.Errorf("Request should have contained object 3, received %+v", req.Objects)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Second batch was not sent after the interval")
	}

	b.Close()
	if n := len(s.objects()); n != 2 {
		t.Errorf("Close() should not have sent anything, received %d requests in total", n)
	}
}

func TestBatcher_Empty(t *testing.T) {
	setBatchDefaults(t, 3, time.Millisecond)
	s := mockSend(t, nil)

	NewBatcher("bucket").Close()
	time.Sleep(10 * time.Millisecond)

	if n := len(s.objects()); n != 0 {
		t.Errorf("Nothing should have been sent, received %d requests", n)
	}
}

func TestBatcher_CloseWaits(t *testing.T) {
	setBatchDefaults(t, 1000, time.Millisecond)
	mockSend(t, nil)

	var done atomic.Bool
	Send = func(Request) error {
		time.Sleep(100 * time.Millisecond)
		done.Store(true)

		return nil
	}

	b := NewBatcher("bucket")
	b.Add("1")
	time.Sleep(20 * time.Millisecond) // Timer fires and sending starts

	b.Close()
	if !done.Load() {
		t.Error("Close() returned before the batch sent by the timer was finished")
	}
}

func TestBatcher_Concurrent(t *testing.T) {
	setBatchDefaults(t, 7, time.Millisecond)
	s := mockSend(t, errExpected) // Failing to send should not stop later batches

	b := NewBatcher("bucket")
	var wg sync.WaitGroup
	for i := range 500 {
		wg.Go(func() {
			b.Add(strconv.Itoa(i))
			if i%50 == 0 {
				time.Sleep(2 * time.Millisecond) // Let the timer fire in between
			}
		})
	}
	wg.Wait()
	b.Close()

	// Every object should be sent exactly once, and no batch should be too large
	received := map[string]int{}
	for _, names := range s.objects() {
		if len(names) == 0 || len(names) > 7 {
			t.Errorf("Batch has invalid size %d", len(names))
		}
		for _, name := range names {
			received[name]++
		}
	}
	for i := range 500 {
		if n := received[strconv.Itoa(i)]; n != 1 {
			t.Errorf("Object %d was sent %d times", i, n)
		}
	}
}
