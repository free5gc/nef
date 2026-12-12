package context

import (
	"sync"
	"testing"

	"github.com/free5gc/openapi/models"
	"go.mongodb.org/mongo-driver/bson"
)

// fakeStore is an in-memory mongoStore used so persistence logic (struct<->map
// conversion, counter/high-water-mark restoration) can be unit-tested without a
// real MongoDB — this repo's CI has no MongoDB service container available.
type fakeStore struct {
	mu   sync.Mutex
	data map[string][]map[string]interface{}
}

func newFakeStore() *fakeStore {
	return &fakeStore{data: make(map[string][]map[string]interface{})}
}

func matchesFilter(doc map[string]interface{}, filter bson.M) bool {
	for k, v := range filter {
		if doc[k] != v {
			return false
		}
	}
	return true
}

func (f *fakeStore) PutOne(collName string, filter bson.M, putData map[string]interface{}) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	docs := f.data[collName]
	for i, d := range docs {
		if matchesFilter(d, filter) {
			docs[i] = putData
			return nil
		}
	}
	f.data[collName] = append(docs, putData)
	return nil
}

func (f *fakeStore) DeleteOne(collName string, filter bson.M) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	docs := f.data[collName]
	for i, d := range docs {
		if matchesFilter(d, filter) {
			f.data[collName] = append(docs[:i], docs[i+1:]...)
			return nil
		}
	}
	return nil
}

func (f *fakeStore) GetMany(collName string, filter bson.M) ([]map[string]interface{}, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []map[string]interface{}
	for _, d := range f.data[collName] {
		if matchesFilter(d, filter) {
			out = append(out, d)
		}
	}
	return out, nil
}

// newFakeNefContext builds a NefContext wired to a fresh fake store, as if
// InitMongoDB had connected successfully, without touching any real MongoDB.
func newFakeNefContext() (*NefContext, *fakeStore) {
	fs := newFakeStore()
	return &NefContext{
		afs:        make(map[string]*AfData),
		mongoStore: fs,
		mongoReady: true,
	}, fs
}

func TestSaveDeleteAreNoOpsWhenMongoNotReady(t *testing.T) {
	// Zero-value NefContext: mongoReady is false, mongoStore is nil. Confirms
	// deployments/tests without a mongodb config behave exactly as before this
	// feature existed — these calls must be true no-ops, not nil-pointer panics.
	nefCtx := &NefContext{afs: make(map[string]*AfData)}

	nefCtx.SaveTiSub("af1", &AfSubscription{SubID: "1", TiSub: &models.Nef_TrafInfl_TrafficInfluSub{}})
	nefCtx.DeleteTiSub("af1", "1")
	nefCtx.SaveMonSub("af1", &AfMonitoringSubscription{
		SubID: "1", MonSub: &models.Nef_MonEvt_MonitoringEventSubscription{},
	})
	nefCtx.DeleteMonSub("af1", "1")
	nefCtx.SavePfdTrans("af1", &AfPfdTransaction{TransID: "1", ExtAppIDs: map[string]struct{}{}})
	nefCtx.DeletePfdTrans("af1", "1")
	nefCtx.LoadPersistedState()
	// No panics, and nothing to assert against — these must be true no-ops.
}

func TestSaveAndLoadTiSub(t *testing.T) {
	nefCtx, _ := newFakeNefContext()

	tiSub := &models.Nef_TrafInfl_TrafficInfluSub{
		NotificationDestination: "https://af.example.com/notify",
		AfAppId:                 "app1",
	}
	sub := &AfSubscription{SubID: "3", NotifCorreID: "7", TiSub: tiSub, AppSessID: "sess1"}
	nefCtx.SaveTiSub("af1", sub)

	reloaded, _ := newFakeNefContext()
	reloaded.mongoStore = nefCtx.mongoStore
	reloaded.LoadPersistedState()

	af := reloaded.GetAf("af1")
	if af == nil {
		t.Fatal("expected af1 to be reloaded")
	}
	got, ok := af.Subs["3"]
	if !ok {
		t.Fatal("expected sub 3 to be reloaded")
	}
	if got.NotifCorreID != "7" || got.AppSessID != "sess1" {
		t.Fatalf("unexpected reloaded sub: %+v", got)
	}
	if got.TiSub == nil || got.TiSub.NotificationDestination != tiSub.NotificationDestination {
		t.Fatalf("unexpected reloaded TiSub: %+v", got.TiSub)
	}
	if af.NumSubscID != 3 {
		t.Fatalf("expected NumSubscID restored to 3, got %d", af.NumSubscID)
	}

	nefCtx.DeleteTiSub("af1", "3")
	reloaded2, _ := newFakeNefContext()
	reloaded2.mongoStore = nefCtx.mongoStore
	reloaded2.LoadPersistedState()
	if af2 := reloaded2.GetAf("af1"); af2 != nil {
		if _, ok := af2.Subs["3"]; ok {
			t.Fatal("expected sub 3 to have been deleted")
		}
	}
}

func TestSaveAndLoadMonSubRemainingReports(t *testing.T) {
	nefCtx, _ := newFakeNefContext()

	monSub := &models.Nef_MonEvt_MonitoringEventSubscription{
		NotificationDestination: "https://af.example.com/notify",
	}
	sub := &AfMonitoringSubscription{
		SubID: "5", NotifCorreID: "11", MonSub: monSub, AmfSubID: "amf-sub-1", RemainingReports: 2,
	}
	nefCtx.SaveMonSub("af1", sub)

	reloaded, _ := newFakeNefContext()
	reloaded.mongoStore = nefCtx.mongoStore
	reloaded.LoadPersistedState()

	af := reloaded.GetAf("af1")
	got, ok := af.MonSubs["5"]
	if !ok {
		t.Fatal("expected monitoring sub 5 to be reloaded")
	}
	if got.AmfSubID != "amf-sub-1" || got.RemainingReports != 2 {
		t.Fatalf("unexpected reloaded monitoring sub: %+v", got)
	}
	if af.NumMonSubscID != 5 {
		t.Fatalf("expected NumMonSubscID restored to 5, got %d", af.NumMonSubscID)
	}
}

func TestLoadPersistedStateRestoresGlobalCorreIDHighWaterMark(t *testing.T) {
	nefCtx, _ := newFakeNefContext()

	nefCtx.SaveTiSub("af1", &AfSubscription{
		SubID: "1", NotifCorreID: "5", TiSub: &models.Nef_TrafInfl_TrafficInfluSub{},
	})
	nefCtx.SaveMonSub("af1", &AfMonitoringSubscription{
		SubID: "1", NotifCorreID: "9", MonSub: &models.Nef_MonEvt_MonitoringEventSubscription{},
	})

	reloaded, _ := newFakeNefContext()
	reloaded.mongoStore = nefCtx.mongoStore
	reloaded.LoadPersistedState()

	if reloaded.numCorreID != 9 {
		t.Fatalf("expected global numCorreID restored to the max (9), got %d", reloaded.numCorreID)
	}
	if next := reloaded.NewCorreID(); next != 10 {
		t.Fatalf("expected next correID to continue from the restored high-water mark (10), got %d", next)
	}
}

func TestLoadPersistedStateHighWaterMarkToleratesGaps(t *testing.T) {
	nefCtx, _ := newFakeNefContext()

	// Out-of-order/non-contiguous subIDs (e.g. "2" then "10", as if "1".."9" minus
	// "2" had been deleted over time): the restored counter must be the max seen,
	// not the count of records, so a newly minted SubID can never collide with one
	// still present in Mongo.
	nefCtx.SaveTiSub("af1", &AfSubscription{SubID: "2", TiSub: &models.Nef_TrafInfl_TrafficInfluSub{}})
	nefCtx.SaveTiSub("af1", &AfSubscription{SubID: "10", TiSub: &models.Nef_TrafInfl_TrafficInfluSub{}})

	reloaded, _ := newFakeNefContext()
	reloaded.mongoStore = nefCtx.mongoStore
	reloaded.LoadPersistedState()

	af := reloaded.GetAf("af1")
	if af.NumSubscID != 10 {
		t.Fatalf("expected NumSubscID restored to the max seen (10), got %d", af.NumSubscID)
	}
	newSub := af.NewSub(1, &models.Nef_TrafInfl_TrafficInfluSub{})
	if newSub.SubID != "11" {
		t.Fatalf("expected a newly minted SubID to continue past the restored max, got %q", newSub.SubID)
	}
}

func TestSaveAndLoadPfdTrans(t *testing.T) {
	nefCtx, _ := newFakeNefContext()

	trans := &AfPfdTransaction{TransID: "4", ExtAppIDs: map[string]struct{}{"app1": {}, "app2": {}}}
	nefCtx.SavePfdTrans("af1", trans)

	reloaded, _ := newFakeNefContext()
	reloaded.mongoStore = nefCtx.mongoStore
	reloaded.LoadPersistedState()

	af := reloaded.GetAf("af1")
	got, ok := af.PfdTrans["4"]
	if !ok {
		t.Fatal("expected transaction 4 to be reloaded")
	}
	if len(got.ExtAppIDs) != 2 {
		t.Fatalf("expected 2 extAppIDs, got %+v", got.ExtAppIDs)
	}
	if _, ok := got.ExtAppIDs["app1"]; !ok {
		t.Fatalf("expected app1 to be present, got %+v", got.ExtAppIDs)
	}
	if _, ok := got.ExtAppIDs["app2"]; !ok {
		t.Fatalf("expected app2 to be present, got %+v", got.ExtAppIDs)
	}
	if af.NumTransID != 4 {
		t.Fatalf("expected NumTransID restored to 4, got %d", af.NumTransID)
	}

	nefCtx.DeletePfdTrans("af1", "4")
	reloaded2, _ := newFakeNefContext()
	reloaded2.mongoStore = nefCtx.mongoStore
	reloaded2.LoadPersistedState()
	if af2 := reloaded2.GetAf("af1"); af2 != nil {
		if _, ok := af2.PfdTrans["4"]; ok {
			t.Fatal("expected transaction 4 to have been deleted")
		}
	}
}

func TestToInt32(t *testing.T) {
	cases := []struct {
		in   interface{}
		want int32
	}{
		{int32(3), 3},
		{int64(4), 4},
		{float64(5), 5},
		{float32(6), 6},
		{"not a number", 0},
		{nil, 0},
	}
	for _, c := range cases {
		if got := toInt32(c.in); got != c.want {
			t.Errorf("toInt32(%#v) = %d, want %d", c.in, got, c.want)
		}
	}
}
