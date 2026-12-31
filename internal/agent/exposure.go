package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
)

// Topic is the Kafka topic that exposure events are published to.
const Topic = "flagpole.exposures"

// ExposureBuffer is how many exposure events the agent holds in memory while
// Kafka is slow or down. Events that arrive when it is full are dropped.
const ExposureBuffer = 10_000

// Exposure says that a unit, usually a user, was assigned a variant of an
// experiment. The client sends it as JSON, and the agent publishes the same
// JSON to Kafka.
type Exposure struct {
	Experiment string    `json:"experiment"` // "<tenant>/<key>"
	Variant    string    `json:"variant"`
	Unit       string    `json:"unit"`
	Time       time.Time `json:"time"` // when the client made the assignment
}

// NewProducer returns a Kafka client that publishes to one topic and holds at
// most buffer records that Kafka has not confirmed yet. It does not connect
// here, so the agent starts whether or not Kafka is up.
func NewProducer(brokers []string, topic string, buffer int) (*kgo.Client, error) {
	return kgo.NewClient(
		kgo.SeedBrokers(brokers...),
		kgo.DefaultProduceTopic(topic),
		kgo.AllowAutoTopicCreation(), // the first event creates the topic
		kgo.MaxBufferedRecords(buffer),
	)
}

// exposures serves POST /v1/exposures: the service in the same pod sends a
// JSON list of events. The answer never waits for Kafka.
func (a *Agent) exposures(w http.ResponseWriter, r *http.Request) {
	var events []Exposure
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&events); err != nil {
		http.Error(w, "want a JSON list of exposure events: "+err.Error(), http.StatusBadRequest)
		return
	}
	for _, e := range events {
		if e.Experiment == "" || e.Variant == "" || e.Unit == "" || e.Time.IsZero() {
			http.Error(w, "every event needs experiment, variant, unit and time", http.StatusBadRequest)
			return
		}
	}
	for _, e := range events {
		a.publish(e)
	}
	w.WriteHeader(http.StatusAccepted)
}

// publish hands one event to the Kafka client, which sends it in the
// background and keeps trying while Kafka is down. An event is dropped, and
// counted, when the client's buffer is full or the agent has no Kafka.
func (a *Agent) publish(e Exposure) {
	if a.Kafka == nil {
		a.dropped.Add(1)
		return
	}
	value, _ := json.Marshal(e) // strings and a time: cannot fail
	// The same experiment and unit always go to the same partition, so two
	// events for one pair are read in the order they were sent.
	record := &kgo.Record{Key: []byte(e.Experiment + "/" + e.Unit), Value: value}
	// TryProduce returns at once. With a full buffer it calls the function
	// below with an error instead of waiting for room.
	a.Kafka.TryProduce(context.Background(), record, func(_ *kgo.Record, err error) {
		if err != nil {
			a.dropped.Add(1)
		}
	})
}
