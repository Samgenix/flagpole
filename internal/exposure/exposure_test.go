package exposure

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/Samgenix/flagpole/internal/store"
	"github.com/Samgenix/flagpole/internal/store/storetest"
)

var ctx = context.Background()

// brokers is the Kafka from docker-compose.yml, or KAFKA_BROKERS if set.
func brokers() []string {
	if b := os.Getenv("KAFKA_BROKERS"); b != "" {
		return strings.Split(b, ",")
	}
	return []string{"127.0.0.1:9092"}
}

// newTopic returns a topic name no other test or run has used. The first
// message creates it, with one partition.
func newTopic() string {
	return fmt.Sprintf("test-exposures-%d", time.Now().UnixNano())
}

// publish sends the events to the topic, in order, and returns once Kafka
// has confirmed every one.
func publish(t *testing.T, topic string, events ...store.Exposure) {
	t.Helper()
	producer, err := kgo.NewClient(kgo.SeedBrokers(brokers()...), kgo.DefaultProduceTopic(topic), kgo.AllowAutoTopicCreation())
	if err != nil {
		t.Fatal(err)
	}
	defer producer.Close()
	var records []*kgo.Record
	for _, e := range events {
		value, _ := json.Marshal(e)
		records = append(records, &kgo.Record{Key: []byte(e.Experiment + "/" + e.Unit), Value: value})
	}
	if err := producer.ProduceSync(ctx, records...).FirstErr(); err != nil {
		t.Fatalf("publish to Kafka (is `make up` running?): %v", err)
	}
}

// start runs the consumer in the background and returns a function that
// stops it and waits until it has ended.
func start(s *store.Store, topic, group string) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		Run(ctx, s, brokers(), topic, group)
		close(done)
	}()
	return func() {
		cancel()
		<-done
	}
}

// counts returns the stored units per variant, as "experiment variant" -> units.
func counts(t *testing.T, s *store.Store) map[string]int64 {
	t.Helper()
	rows, err := s.ExposureCounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]int64{}
	for _, r := range rows {
		out[r.Experiment+" "+r.Variant] = r.Units
	}
	return out
}

func total(t *testing.T, s *store.Store) int64 {
	var n int64
	for _, units := range counts(t, s) {
		n += units
	}
	return n
}

// waitFor waits until the table holds want rows.
func waitFor(t *testing.T, s *store.Store, want int64) {
	t.Helper()
	for start := time.Now(); total(t, s) != want; time.Sleep(20 * time.Millisecond) {
		if time.Since(start) > 30*time.Second {
			t.Fatalf("%d exposures stored after 30s, want %d", total(t, s), want)
		}
	}
}

func TestTheSameMessageTwiceStoresOneRow(t *testing.T) {
	s := storetest.Open(t)
	topic := newTopic()
	at := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	first := store.Exposure{Experiment: "demo/button_color", Variant: "blue", Unit: "user-1", Time: at}
	// The same user in the same experiment, reported later by another pod
	// after the weights changed: still the same pair.
	later := store.Exposure{Experiment: "demo/button_color", Variant: "green", Unit: "user-1", Time: at.Add(time.Hour)}
	publish(t, topic,
		first, first, later,
		store.Exposure{Experiment: "demo/button_color", Variant: "green", Unit: "user-2", Time: at},
		// The same user in another experiment is another pair.
		store.Exposure{Experiment: "demo/banner", Variant: "wide", Unit: "user-1", Time: at},
	)
	// Not an event, and an event with no unit: both skipped, and neither
	// stops the consumer from reaching the event after them.
	producer, err := kgo.NewClient(kgo.SeedBrokers(brokers()...), kgo.DefaultProduceTopic(topic))
	if err != nil {
		t.Fatal(err)
	}
	defer producer.Close()
	bad := []*kgo.Record{{Value: []byte(`not json`)}, {Value: []byte(`{"experiment":"demo/banner","variant":"wide","unit":"","time":"2026-12-31T12:00:00Z"}`)}}
	if err := producer.ProduceSync(ctx, bad...).FirstErr(); err != nil {
		t.Fatal(err)
	}
	publish(t, topic, store.Exposure{Experiment: "demo/banner", Variant: "narrow", Unit: "user-3", Time: at})

	defer start(s, topic, topic)()
	waitFor(t, s, 4)
	time.Sleep(500 * time.Millisecond) // time for a row too many
	want := map[string]int64{"demo/button_color blue": 1, "demo/button_color green": 1, "demo/banner wide": 1, "demo/banner narrow": 1}
	if got := counts(t, s); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("counts = %v, want %v", got, want)
	}
}

// 10,000 users, each reported twice, and the consumer is stopped while it is
// working. After a restart, and then a replay of the whole topic, the counts
// are exactly the number of users.
func TestStoppingTheConsumerMidStreamLosesNothingAndStoresNoDuplicates(t *testing.T) {
	s := storetest.Open(t)
	topic := newTopic()
	const users = 10_000
	want := map[string]int64{}
	var events []store.Exposure
	for i := range users {
		variant := "blue"
		if i%3 == 0 {
			variant = "green"
		}
		want["demo/button_color "+variant]++
		events = append(events, store.Exposure{Experiment: "demo/button_color", Variant: variant, Unit: fmt.Sprintf("user-%d", i), Time: time.Now().UTC()})
	}
	publish(t, topic, events...)
	publish(t, topic, events...) // every message a second time

	// First run: stopped as soon as it has stored something.
	stop := start(s, topic, topic)
	for start := time.Now(); total(t, s) == 0; time.Sleep(time.Millisecond) {
		if time.Since(start) > 30*time.Second {
			t.Fatal("nothing stored after 30s")
		}
	}
	stop()
	stored := total(t, s)
	t.Logf("stopped the consumer with %d of %d users stored", stored, users)
	if stored >= users {
		t.Fatalf("the consumer had finished before it was stopped (%d stored), so this run proves nothing about a restart", stored)
	}

	// Second run, same consumer group: it carries on from the last offset the
	// first run committed.
	stop = start(s, topic, topic)
	waitFor(t, s, users)
	stop()
	if got := counts(t, s); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("after the restart: counts = %v, want %v", got, want)
	}

	// Third run, a new consumer group: it has no offset, so it reads the
	// whole topic again from the start. A last, new event tells us when it
	// has got to the end, because a partition is read in order.
	publish(t, topic, store.Exposure{Experiment: "demo/button_color", Variant: "blue", Unit: "the-last-one", Time: time.Now().UTC()})
	want["demo/button_color blue"]++
	defer start(s, topic, topic+"-replay")()
	waitFor(t, s, users+1)
	if got := counts(t, s); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("after replaying %d messages: counts = %v, want %v", 2*users+1, got, want)
	}
}
