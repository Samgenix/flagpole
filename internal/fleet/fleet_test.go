package fleet

import (
	"fmt"
	"testing"
	"time"
)

func TestASilentPodIsMarkedStaleThenForgotten(t *testing.T) {
	f := New()
	f.StaleAfter, f.ForgetAfter = 50*time.Millisecond, 300*time.Millisecond

	f.Report("pod-a", []string{"checkout"}, 7, true)
	if got := f.List(); len(got) != 1 || got[0].Stale {
		t.Fatalf("just after a poll: %+v, want one pod, not stale", got)
	}
	if got := f.Live("checkout"); len(got) != 1 {
		t.Fatalf("live pods of checkout: %+v, want pod-a", got)
	}
	if got := f.Live("search"); len(got) != 0 {
		t.Fatalf("live pods of search: %+v, want none: pod-a does not subscribe to it", got)
	}

	time.Sleep(100 * time.Millisecond)
	if got := f.List(); len(got) != 1 || !got[0].Stale || got[0].Cursor != 7 {
		t.Fatalf("after missing its polls: %+v, want the pod still listed, stale, with its last cursor", got)
	}
	if got := f.Live("checkout"); len(got) != 0 {
		t.Fatalf("live pods of checkout: %+v, want none: pod-a is stale", got)
	}

	f.Report("pod-a", []string{"checkout"}, 8, true)
	if got := f.List(); len(got) != 1 || got[0].Stale || got[0].Cursor != 8 {
		t.Fatalf("after polling again: %+v, want not stale, cursor 8", got)
	}

	time.Sleep(400 * time.Millisecond)
	if got := f.List(); len(got) != 0 {
		t.Fatalf("long after its last poll: %+v, want the pod forgotten", got)
	}
}

// Check one by hand: `printf pod-a | shasum -a 256` starts 9bb860b4. As a
// number that is 2,612,551,860, and the remainder after dividing by 10,000 is 1860.
func TestBucketIsFixedByTheNameAndSpreadEvenly(t *testing.T) {
	if got := Bucket("pod-a"); got != 1860 {
		t.Fatalf("Bucket(pod-a) = %d, want 1860", got)
	}
	const pods = 100000
	under := 0 // pods in the first 10% of the buckets
	for i := range pods {
		b := Bucket(fmt.Sprintf("demo-%d", i))
		if b < 0 || b >= Buckets {
			t.Fatalf("bucket %d is outside 0 to %d", b, Buckets-1)
		}
		if b < Buckets/10 {
			under++
		}
	}
	t.Logf("%d of %d pods are in the first 10%% of the buckets", under, pods)
	if under < pods*9/100 || under > pods*11/100 {
		t.Errorf("%d of %d pods are in the first 10%% of the buckets, want close to 10%%", under, pods)
	}
}

// The health gate decides from reports in a row, so the counts must start
// again when the answer changes, and when the pod moves to another version.
func TestHealthReportsAreCountedInARow(t *testing.T) {
	f := New()
	count := func() (healthy, failed int) {
		p := f.List()[0]
		return p.Healthy, p.Failed
	}
	f.Report("pod-a", []string{"checkout"}, 7, true)
	f.Report("pod-a", []string{"checkout"}, 7, true)
	if h, x := count(); h != 2 || x != 0 {
		t.Fatalf("after two healthy reports: healthy %d, failed %d; want 2, 0", h, x)
	}
	f.Report("pod-a", []string{"checkout"}, 7, false)
	if h, x := count(); h != 0 || x != 1 {
		t.Fatalf("after a failed report: healthy %d, failed %d; want 0, 1", h, x)
	}
	f.Report("pod-a", []string{"checkout"}, 7, false)
	// A new cursor: the pod holds something else now, and what it reported
	// about the old version says nothing about this one.
	f.Report("pod-a", []string{"checkout"}, 8, false)
	if h, x := count(); h != 0 || x != 1 {
		t.Fatalf("after a failed report at a new cursor: healthy %d, failed %d; want 0, 1", h, x)
	}
}
