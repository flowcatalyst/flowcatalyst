package dispatchjobdescriptor

import (
	"context"
	"log/slog"
	"strings"
)

// SubscriptionNames is the batched subscription-name read the labeller needs
// (subscription.Repository.NamesByIDs).
type SubscriptionNames interface {
	NamesByIDs(ctx context.Context, ids []string) (map[string]string, error)
}

// DescriptorNames is the batched catalogue read the labeller needs
// (Repository.NamesByCodes).
type DescriptorNames interface {
	NamesByCodes(ctx context.Context, codes []string) (map[string]string, error)
}

// JobRef is what labelling a dispatch job reads from it.
type JobRef struct {
	SubscriptionID *string
	Code           string
	// Descriptor is the descriptor stored on the job row: older fanned-out
	// jobs carry their subscription's name there, and a direct job's sender
	// may still send one.
	Descriptor *string
}

// Labeler names dispatch jobs for display, at read time: the name is never
// written per job. Either reader may be nil (that step is skipped).
type Labeler struct {
	Subscriptions SubscriptionNames
	Descriptors   DescriptorNames
}

// Names returns each job's display name, in the order of refs, with at most
// one subscription read and one catalogue read for the whole slice:
//
//  1. a job raised by a subscription: the subscription's name;
//  2. any other job: the catalogue's name for its code;
//  3. otherwise the descriptor stored on the job.
//
// The name is "" when none of these is known; the caller falls back to the
// code. A failed read is logged and that step skipped: a label never fails a
// page.
func (l Labeler) Names(ctx context.Context, refs []JobRef) []string {
	var subIDs, codes []string
	seenSub, seenCode := map[string]bool{}, map[string]bool{}
	for _, r := range refs {
		if id := deref(r.SubscriptionID); id != "" {
			if !seenSub[id] {
				seenSub[id] = true
				subIDs = append(subIDs, id)
			}
			continue
		}
		if r.Code != "" && !seenCode[r.Code] {
			seenCode[r.Code] = true
			codes = append(codes, r.Code)
		}
	}
	var subNames, codeNames map[string]string
	if len(subIDs) > 0 && l.Subscriptions != nil {
		names, err := l.Subscriptions.NamesByIDs(ctx, subIDs)
		if err != nil {
			slog.WarnContext(ctx, "dispatch job labels: subscription names not read", "err", err)
		}
		subNames = names
	}
	if len(codes) > 0 && l.Descriptors != nil {
		names, err := l.Descriptors.NamesByCodes(ctx, codes)
		if err != nil {
			slog.WarnContext(ctx, "dispatch job labels: descriptor names not read", "err", err)
		}
		codeNames = names
	}
	out := make([]string, len(refs))
	for i, r := range refs {
		var name string
		if id := deref(r.SubscriptionID); id != "" {
			name = subNames[id]
		} else {
			name = codeNames[r.Code]
		}
		if strings.TrimSpace(name) == "" {
			name = strings.TrimSpace(deref(r.Descriptor))
		}
		out[i] = name
	}
	return out
}

// Name is Names for one job.
func (l Labeler) Name(ctx context.Context, ref JobRef) string {
	return l.Names(ctx, []JobRef{ref})[0]
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
