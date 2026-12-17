package egress

import (
	"context"
	"testing"
	"time"
)

func TestScopedAnswersCannotCrossSessionsOrPersist(t *testing.T) {
	wake := make(chan string, 4)
	b := New(func(id string) { wake <- id })
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	done := make(chan Answer, 1)
	go func() { done <- b.AskScoped(ctx, "one", "target.example", "policy-one") }()
	<-wake
	q := b.Pending("one")[0]
	wrong := q
	wrong.SessionID = "two"
	if b.Answer(wrong, AnswerOnce) {
		t.Fatal("cross-session answer accepted")
	}
	wrong = q
	wrong.PolicyID = "policy-two"
	if b.Answer(wrong, AnswerOnce) {
		t.Fatal("cross-policy answer accepted")
	}
	wrong = q
	wrong.Host = "other.example"
	if b.Answer(wrong, AnswerOnce) {
		t.Fatal("cross-host answer accepted")
	}
	if !b.Answer(q, AnswerOnce) || <-done != AnswerOnce {
		t.Fatal("valid once answer failed")
	}
	if b.Answer(q, AnswerOnce) {
		t.Fatal("replayed answer accepted")
	}
	go func() { done <- b.AskScoped(ctx, "one", "target.example", "policy-one") }()
	var pending []Question
	for i := 0; i < 100; i++ {
		pending = b.Pending("one")
		if len(pending) > 0 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if len(pending) != 1 {
		t.Fatal("once persisted unexpectedly")
	}
	if b.Answer(pending[0], AnswerAlways) || <-done != AnswerUnanswered {
		t.Fatal("scoped request granted global permission")
	}
}
