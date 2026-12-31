package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"

	flagpole "github.com/Samgenix/flagpole/client"
)

// brokers is the Kafka from docker-compose.yml, or KAFKA_BROKERS if set.
func brokers() []string {
	if b := os.Getenv("KAFKA_BROKERS"); b != "" {
		return strings.Split(b, ",")
	}
	return []string{"127.0.0.1:9092"}
}

// exposureAgent starts an agent's HTTP side with a file that holds a 50/50
// experiment, demo/button_color. Its events go to the given brokers, on a
// topic of this test's own.
func exposureAgent(t *testing.T, brokers []string, buffer int) (a *Agent, url, path, topic string) {
	t.Helper()
	db, path := openFile(t)
	experiment := Version{Seq: 1, Tenant: "demo", Key: "button_color", Schema: json.RawMessage(`{"type":"experiment"}`),
		Value: json.RawMessage(`{"variants":[{"name":"blue","weight":50},{"name":"green","weight":50}]}`)}
	if err := Apply(ctx, db, []Version{experiment}, 1); err != nil {
		t.Fatal(err)
	}
	topic = fmt.Sprintf("test-exposures-%d", time.Now().UnixNano())
	producer, err := NewProducer(brokers, topic, buffer)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(producer.Close)
	a = &Agent{DB: db, Kafka: producer}
	srv := httptest.NewServer(a.Handler())
	t.Cleanup(srv.Close)
	return a, srv.URL, path, topic
}

// read returns the events on a topic, from its start, once there are at
// least want of them. It then waits a little longer, so that a message too
// many is seen as well.
func read(t *testing.T, topic string, want int) []Exposure {
	t.Helper()
	consumer, err := kgo.NewClient(kgo.SeedBrokers(brokers()...), kgo.ConsumeTopics(topic),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()))
	if err != nil {
		t.Fatal(err)
	}
	defer consumer.Close()

	var events []Exposure
	deadline := time.Now().Add(20 * time.Second)
	for len(events) < want {
		if time.Now().After(deadline) {
			t.Fatalf("%d of %d messages on %s after 20s (is `make up` running?)", len(events), want, topic)
		}
		events = append(events, poll(t, consumer, time.Second)...)
	}
	return append(events, poll(t, consumer, time.Second)...)
}

// poll returns what arrives within the wait.
func poll(t *testing.T, consumer *kgo.Client, wait time.Duration) []Exposure {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	var events []Exposure
	consumer.PollFetches(ctx).EachRecord(func(r *kgo.Record) {
		var e Exposure
		if err := json.Unmarshal(r.Value, &e); err != nil {
			t.Errorf("message %q is not an exposure event: %v", r.Value, err)
		}
		events = append(events, e)
	})
	return events
}

// The whole path of T16: the client library, the agent's endpoint, Kafka.
func TestAnAssignmentProducesOneMessage(t *testing.T) {
	_, url, path, topic := exposureAgent(t, brokers(), ExposureBuffer)
	c, err := flagpole.OpenWithAgent(path, url)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	before := time.Now()
	// user-1 is asked for three times, user-2 once: two assignments.
	want := map[string]string{}
	for _, unit := range []string{"user-1", "user-1", "user-2", "user-1"} {
		want[unit] = c.Variant("demo", "button_color", unit, "none")
	}
	// Not an assignment: no such experiment, so the default came back.
	c.Variant("demo", "no_such_experiment", "user-1", "none")

	events := read(t, topic, 2)
	if len(events) != 2 {
		t.Fatalf("%d messages, want 2: %+v", len(events), events)
	}
	for _, e := range events {
		if e.Experiment != "demo/button_color" || e.Variant != want[e.Unit] || e.Variant == "none" {
			t.Errorf("message %+v, want demo/button_color with %s's variant %q", e, e.Unit, want[e.Unit])
		}
		if e.Time.Before(before.Add(-time.Second)) || e.Time.After(time.Now()) {
			t.Errorf("message time %v is not the time of the assignment (test began %v)", e.Time, before)
		}
		delete(want, e.Unit)
	}
	if len(want) != 0 {
		t.Errorf("no message for %v", want)
	}
}

// With Kafka unreachable the agent still answers at once, keeps what fits in
// its buffer and counts the rest as dropped; an assignment in the service
// takes no longer than a map lookup and a hash.
func TestAStoppedKafkaSlowsNothingAndDropsAreCounted(t *testing.T) {
	// Nothing listens on port 1.
	a, url, path, _ := exposureAgent(t, []string{"127.0.0.1:1"}, 100)

	// 150 events for a buffer of 100, sent straight to the agent.
	var events []Exposure
	for i := range 150 {
		events = append(events, Exposure{Experiment: "demo/button_color", Variant: "blue", Unit: fmt.Sprintf("user-%d", i), Time: time.Now()})
	}
	body, _ := json.Marshal(events)
	start := time.Now()
	resp, err := http.Post(url+"/v1/exposures", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if took := time.Since(start); resp.StatusCode != http.StatusAccepted || took > time.Second {
		t.Fatalf("status %d after %v, want 202 within a second", resp.StatusCode, took)
	}
	for start := time.Now(); a.dropped.Load() != 50; time.Sleep(10 * time.Millisecond) {
		if time.Since(start) > 5*time.Second {
			t.Fatalf("%d events counted as dropped, want 50", a.dropped.Load())
		}
	}
	// The count is on /status.
	var st Status
	resp, err = http.Get(url + "/status")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil || st.ExposuresDropped != 50 {
		t.Fatalf("/status says %d dropped (%v), want 50", st.ExposuresDropped, err)
	}

	// Now the service's side: 2,000 first assignments while Kafka is down.
	c, err := flagpole.OpenWithAgent(path, url)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	const calls = 2000
	start = time.Now()
	for i := range calls {
		if c.Variant("demo", "button_color", fmt.Sprintf("unit-%d", i), "none") == "none" {
			t.Fatal("no variant assigned")
		}
	}
	took := time.Since(start)
	t.Logf("%d assignments with Kafka down: %v, %v each", calls, took, took/calls)
	// A blocking send would wait for the HTTP timeout, seconds per call.
	if took > 2*time.Second {
		t.Fatalf("%d assignments took %v with Kafka down, want well under 2s", calls, took)
	}
}

func TestExposuresRejectsWhatIsNotAnEvent(t *testing.T) {
	_, url, _, _ := exposureAgent(t, []string{"127.0.0.1:1"}, 100)
	for _, body := range []string{`not json`, `{"experiment":"a/b"}`, `[{"experiment":"a/b","variant":"blue","unit":"","time":"2026-01-01T00:00:00Z"}]`} {
		resp, err := http.Post(url+"/v1/exposures", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", body, resp.StatusCode)
		}
	}
}
