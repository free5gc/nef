//go:build realmongo

package context

import (
	"testing"

	"github.com/free5gc/nef/pkg/factory"
	"github.com/free5gc/openapi/models"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
)

// This file is a manual, real-MongoDB verification of the subscription
// persistence feature. It is excluded from normal builds/CI (no MongoDB
// service container is available there) via the realmongo build tag, and is
// meant to be run by hand against a local mongod:
//
//	go test -tags=realmongo ./internal/context/... -run TestRealMongo -v
type fakeNef struct {
	cfg *factory.Config
}

func (f *fakeNef) Config() *factory.Config { return f.cfg }

func newRealMongoConfig() *factory.Config {
	return &factory.Config{
		Configuration: &factory.Configuration{
			Mongodb: &factory.Mongodb{
				Name: "nef_realmongo_test",
				Url:  "mongodb://127.0.0.1:27017",
			},
		},
	}
}

func cleanupRealMongoColls(t *testing.T) {
	t.Helper()
	nefTmp := &fakeNef{cfg: newRealMongoConfig()}
	c := &NefContext{nef: nefTmp, afs: make(map[string]*AfData)}
	c.InitMongoDB(nefTmp.Config().GetMongodb())
	require.True(t, c.mongoReady, "expected a real MongoDB reachable at mongodb://127.0.0.1:27017")
	for _, coll := range []string{tiSubColl, monSubColl, pfdTransColl} {
		docs, err := c.mongoStore.GetMany(coll, bson.M{})
		require.NoError(t, err)
		for _, d := range docs {
			if err := c.mongoStore.DeleteOne(coll, bson.M{"_id": d["_id"]}); err != nil {
				t.Logf("cleanup: delete %s doc: %+v", coll, err)
			}
		}
	}
}

func TestRealMongoFullRestartRoundTrip(t *testing.T) {
	cleanupRealMongoColls(t)
	defer cleanupRealMongoColls(t)

	cfg := newRealMongoConfig()
	nefTmp := &fakeNef{cfg: cfg}

	// --- "boot 1": create subscriptions, as the live API handlers would ---
	ctx1, err := NewContext(nefTmp)
	require.NoError(t, err)
	require.True(t, ctx1.mongoReady)

	af := ctx1.GetOrCreateAf("af1")

	tiSub := &AfSubscription{
		SubID:        "1",
		NotifCorreID: "100",
		TiSub:        &models.Nef_TrafInfl_TrafficInfluSub{Self: "http://nef/ti/1"},
		AppSessID:    "app-sess-1",
	}
	af.Mu.Lock()
	af.Subs[tiSub.SubID] = tiSub
	af.Mu.Unlock()
	ctx1.SaveTiSub("af1", tiSub)

	monSub := &AfMonitoringSubscription{
		SubID:            "1",
		NotifCorreID:     "101",
		MonSub:           &models.Nef_MonEvt_MonitoringEventSubscription{Self: "http://nef/mon/1"},
		AmfSubID:         "amf-sub-1",
		RemainingReports: 3,
	}
	af.Mu.Lock()
	af.MonSubs[monSub.SubID] = monSub
	af.Mu.Unlock()
	ctx1.SaveMonSub("af1", monSub)

	pfdTrans := &AfPfdTransaction{
		TransID:   "1",
		ExtAppIDs: map[string]struct{}{"appA": {}, "appB": {}},
	}
	af.Mu.Lock()
	af.PfdTrans[pfdTrans.TransID] = pfdTrans
	af.Mu.Unlock()
	ctx1.SavePfdTrans("af1", pfdTrans)

	// Simulate a notification decrementing RemainingReports before the restart.
	monSub.RemainingReports--
	ctx1.SaveMonSub("af1", monSub)

	// --- verify documents actually landed in MongoDB, independent of ctx1's own cache ---
	rawTi, err := ctx1.mongoStore.GetMany(tiSubColl, bson.M{"afId": "af1"})
	require.NoError(t, err)
	require.Len(t, rawTi, 1)
	rawMon, err := ctx1.mongoStore.GetMany(monSubColl, bson.M{"afId": "af1"})
	require.NoError(t, err)
	require.Len(t, rawMon, 1)
	require.EqualValues(t, 2, toInt32(rawMon[0]["remainingReports"]))
	rawPfd, err := ctx1.mongoStore.GetMany(pfdTransColl, bson.M{"afId": "af1"})
	require.NoError(t, err)
	require.Len(t, rawPfd, 1)

	// --- "restart": brand new NefContext, same Mongo, nothing carried over in memory ---
	ctx2, err := NewContext(nefTmp)
	require.NoError(t, err)
	require.True(t, ctx2.mongoReady)

	af2 := ctx2.GetAf("af1")
	require.NotNil(t, af2, "AF should be reconstructed from persisted state")

	af2.Mu.RLock()
	gotTi := af2.Subs["1"]
	gotMon := af2.MonSubs["1"]
	gotPfd := af2.PfdTrans["1"]
	af2.Mu.RUnlock()

	require.NotNil(t, gotTi)
	require.Equal(t, "http://nef/ti/1", gotTi.TiSub.Self)
	require.Equal(t, "app-sess-1", gotTi.AppSessID)
	require.Equal(t, "100", gotTi.NotifCorreID)

	require.NotNil(t, gotMon)
	require.Equal(t, "http://nef/mon/1", gotMon.MonSub.Self)
	require.Equal(t, "amf-sub-1", gotMon.AmfSubID)
	require.EqualValues(t, 2, gotMon.RemainingReports, "decremented count must survive the restart, not reset to 3")

	require.NotNil(t, gotPfd)
	require.ElementsMatch(t, []string{"appA", "appB"}, gotPfd.GetExtAppIDs())

	// counters restored to the high-water-mark, not reset to 0 (collision prevention)
	require.EqualValues(t, 1, af2.NumSubscID)
	require.EqualValues(t, 1, af2.NumMonSubscID)
	require.EqualValues(t, 1, af2.NumTransID)
	nextCorreID := ctx2.NewCorreID()
	require.Greater(t, nextCorreID, uint64(101), "global correlation ID must not collide with a reloaded subscription")

	// --- now decrement again post-restart and confirm a second restart sees it ---
	gotMon.RemainingReports--
	ctx2.SaveMonSub("af1", gotMon)

	ctx3, err := NewContext(nefTmp)
	require.NoError(t, err)
	af3 := ctx3.GetAf("af1")
	require.NotNil(t, af3)
	af3.Mu.RLock()
	gotMon3 := af3.MonSubs["1"]
	af3.Mu.RUnlock()
	require.EqualValues(t, 1, gotMon3.RemainingReports,
		"second restart must see the continued decrement, not a reset count")

	// --- deletes must also survive a restart ---
	ctx3.DeleteTiSub("af1", "1")
	ctx3.DeleteMonSub("af1", "1")
	ctx3.DeletePfdTrans("af1", "1")

	ctx4, err := NewContext(nefTmp)
	require.NoError(t, err)
	af4 := ctx4.GetAf("af1")
	if af4 != nil {
		af4.Mu.RLock()
		_, tiStillThere := af4.Subs["1"]
		_, monStillThere := af4.MonSubs["1"]
		_, pfdStillThere := af4.PfdTrans["1"]
		af4.Mu.RUnlock()
		require.False(t, tiStillThere, "deleted TI sub must not reappear after restart")
		require.False(t, monStillThere, "deleted Mon sub must not reappear after restart")
		require.False(t, pfdStillThere, "deleted PFD transaction must not reappear after restart")
	}
}
