// Package exposure moves exposure events from Kafka into Postgres. Kafka may
// deliver a message more than once; the table's primary key keeps one row per
// experiment and unit, so the counts stay exact.
package exposure

import (
	"context"
	"encoding/json"
	"log"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/Samgenix/flagpole/internal/store"
)

// Topic is the Kafka topic the agents publish to (agent.Topic).
const Topic = "flagpole.exposures"

// Group is the consumer group: Kafka keeps, per group, the offset of the last
// message that was stored, and a restarted consumer carries on from there.
const Group = "flagpole-exposures"

// batchSize is the most messages stored and committed in one step.
const batchSize = 500

// Run consumes the topic until ctx is cancelled. When Kafka or Postgres
// fails, it starts again a second later from the last committed offset.
func Run(ctx context.Context, s *store.Store, brokers []string, topic, group string) {
	for ctx.Err() == nil {
		if err := consume(ctx, s, brokers, topic, group); err != nil && ctx.Err() == nil {
			log.Printf("exposure consumer: starting again from the last committed offset: %v", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
}

// consume is one connection's life: read a batch, store it, commit its
// offset, again. The order of the last two is the point. A crash between
// them means the batch is read again after a restart, and storing it again
// changes nothing; committing first could lose a batch that was never stored.
func consume(ctx context.Context, s *store.Store, brokers []string, topic, group string) error {
	consumer, err := kgo.NewClient(
		kgo.SeedBrokers(brokers...),
		kgo.ConsumeTopics(topic),
		kgo.ConsumerGroup(group),
		// A group with no committed offset yet starts at the oldest message.
		kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()),
		// Offsets are committed below, after the write, never on a timer.
		kgo.DisableAutoCommit(),
	)
	if err != nil {
		return err
	}
	defer consumer.Close()

	for {
		fetches := consumer.PollRecords(ctx, batchSize)
		if ctx.Err() != nil {
			return nil
		}
		if err := fetches.Err(); err != nil {
			return err
		}
		var events []store.Exposure
		fetches.EachRecord(func(r *kgo.Record) {
			var e store.Exposure
			if json.Unmarshal(r.Value, &e) != nil || e.Experiment == "" || e.Variant == "" || e.Unit == "" || e.Time.IsZero() {
				// Skipped for good: waiting would block every event after it.
				log.Printf("exposure consumer: skipping a message that is not an exposure event, at offset %d", r.Offset)
				return
			}
			events = append(events, e)
		})
		if err := s.AddExposures(ctx, events); err != nil {
			return err // nothing committed: the batch is read again
		}
		if err := consumer.CommitUncommittedOffsets(ctx); err != nil {
			return err
		}
	}
}
