package scheduler

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
)

func BenchmarkDispatchAuthSignVerifyParallel(b *testing.B) {
	svc := NewDispatchAuthService("0123456789abcdef0123456789abcdef")
	const jobID = "0H9K2M4N6P8Q0R2S"
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			tok := svc.Sign(jobID)
			ok, _ := svc.Verify(jobID, tok)
			if !ok {
				b.Fatal("verify failed")
			}
		}
	})
}

func BenchmarkPollerLaneFor(b *testing.B) {
	p := &PendingJobPoller{lanes: make([]*lane, 16)}
	b.ReportAllocs()
	b.ResetTimer()
	var sink int
	for b.Loop() {
		sink += p.laneFor("tenant-acme:order-123456")
	}
	if sink < 0 {
		b.Fatal(sink)
	}
}

type delayedFakeSQS struct {
	delay time.Duration
}

func (f *delayedFakeSQS) SendMessageBatch(_ context.Context, in *sqs.SendMessageBatchInput, _ ...func(*sqs.Options)) (*sqs.SendMessageBatchOutput, error) {
	time.Sleep(f.delay)
	out := &sqs.SendMessageBatchOutput{
		Successful: make([]sqstypes.SendMessageBatchResultEntry, len(in.Entries)),
	}
	for i, e := range in.Entries {
		out.Successful[i] = sqstypes.SendMessageBatchResultEntry{Id: e.Id}
	}
	return out, nil
}

func (f *delayedFakeSQS) CreateQueue(_ context.Context, _ *sqs.CreateQueueInput, _ ...func(*sqs.Options)) (*sqs.CreateQueueOutput, error) {
	return &sqs.CreateQueueOutput{}, nil
}

func BenchmarkSQSPublish50Ungrouped2msRTT(b *testing.B) {
	pub := testSQSPublisher(&delayedFakeSQS{delay: 2 * time.Millisecond}, stubDestinations{})
	items := make([]PublishItem, 50)
	for i := range items {
		id := "job-" + strconv.Itoa(i)
		items[i] = PublishItem{
			JobID:    id,
			ClientID: "client-1",
			Message: common.Message{
				ID:              id,
				PoolCode:        "DEFAULT-POOL",
				DispatchMode:    common.DispatchImmediate,
				MediationType:   common.MediationTypeHTTP,
				MediationTarget: "http://app/process",
			},
		}
	}
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		unpublished, err := pub.Publish(ctx, items)
		if err != nil || len(unpublished) != 0 {
			b.Fatalf("unexpected publish result: unpublished=%v err=%v", unpublished, err)
		}
	}
}
