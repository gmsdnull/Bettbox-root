package main

import (
	"context"
	"testing"
	"time"
)

func TestDelayBatchRequestCancellationIsIsolated(t *testing.T) {
	parent, cancelParent := context.WithCancel(context.Background())
	defer cancelParent()
	first, firstBatch := startDelayBatchContext(parent, []delayTarget{{Name: "first", Url: "u"}})
	defer finishDelayBatch(firstBatch)
	second, secondBatch := startDelayBatchContext(context.Background(), []delayTarget{{Name: "second", Url: "u"}})
	defer finishDelayBatch(secondBatch)

	cancelParent()
	select {
	case <-first.Done():
	case <-time.After(time.Second):
		t.Fatal("first delay batch did not observe request cancellation")
	}
	if err := second.Err(); err != nil {
		t.Fatalf("canceling one request canceled the other delay batch: %v", err)
	}
}

func TestAsyncDelayHandlersSkipCanceledRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	single := make(chan string, 1)
	handleAsyncTestDelayContext(ctx, `{"proxy-name":"missing","timeout":1000}`, func(value string) { single <- value })
	select {
	case value := <-single:
		if value != "" {
			t.Fatalf("canceled single delay result = %q, want empty result", value)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled single delay did not finish")
	}
	var batch string
	handleAsyncTestDelaysContext(ctx, `{"targets":[{"name":"missing","url":"u"}],"timeout":1000}`, func(value string) { batch = value })
	if batch != "[]" {
		t.Fatalf("canceled batch delay result = %q, want empty result", batch)
	}
}
