package context

import (
	"encoding/json"
	"fmt"
	"strconv"
	"sync"

	"github.com/free5gc/nef/internal/logger"
	"github.com/free5gc/nef/pkg/factory"
	"github.com/free5gc/openapi/models"
	"github.com/free5gc/util/mongoapi"
	"go.mongodb.org/mongo-driver/bson"
)

const (
	tiSubColl    = "nefTrafficInfluenceSub"
	monSubColl   = "nefMonitoringEventSub"
	pfdTransColl = "nefPfdTransaction"
)

// mongoStore is the subset of free5gc/util/mongoapi this file depends on. It
// exists so the restore/counter logic below can be unit-tested with a fake:
// NEF's CI (.github/workflows/go.yml) runs `go test ./...` with no MongoDB
// service container available.
type mongoStore interface {
	PutOne(collName string, filter bson.M, putData map[string]interface{}) error
	DeleteOne(collName string, filter bson.M) error
	GetMany(collName string, filter bson.M) ([]map[string]interface{}, error)
}

type realMongoStore struct{}

func (realMongoStore) PutOne(collName string, filter bson.M, putData map[string]interface{}) error {
	_, err := mongoapi.RestfulAPIPutOne(collName, filter, putData)
	return err
}

func (realMongoStore) DeleteOne(collName string, filter bson.M) error {
	return mongoapi.RestfulAPIDeleteOne(collName, filter)
}

func (realMongoStore) GetMany(collName string, filter bson.M) ([]map[string]interface{}, error) {
	return mongoapi.RestfulAPIGetMany(collName, filter)
}

// InitMongoDB connects this context to MongoDB for persisting AF subscription
// state so it survives a restart. mongodb may be nil (no mongodb configured);
// a connection failure is logged but non-fatal, since the alternative (refusing
// to start) would make a transient DB outage take down NEF entirely for the
// sake of a durability feature, not a correctness one.
func (c *NefContext) InitMongoDB(mongodb *factory.Mongodb) {
	if mongodb == nil {
		return
	}
	if err := mongoapi.SetMongoDB(mongodb.Name, mongodb.Url); err != nil {
		logger.CtxLog.Errorf("InitMongoDB: %+v; continuing without persisted subscription state", err)
		return
	}
	c.mongoStore = realMongoStore{}
	c.mongoReady = true
}

func structToMap(v interface{}) (map[string]interface{}, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var m map[string]interface{}
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return m, nil
}

func mapToStruct(v interface{}, out interface{}) error {
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}

func toInt32(v interface{}) int32 {
	switch n := v.(type) {
	case int32:
		return n
	case int64:
		return int32(n)
	case float64:
		return int32(n)
	case float32:
		return int32(n)
	default:
		return 0
	}
}

func toStringSlice(v interface{}) []string {
	var out []string
	if err := mapToStruct(v, &out); err != nil {
		return nil
	}
	return out
}

// SaveTiSub persists (upserts) a Traffic Influence subscription so it survives a
// NEF restart. Best effort: a failure is logged, not returned, per this feature's
// error-handling policy — the in-memory state (already mutated by the caller) is
// the source of truth for live traffic; only restart-durability degrades.
func (c *NefContext) SaveTiSub(afID string, sub *AfSubscription) {
	if !c.mongoReady || sub == nil {
		return
	}
	tiSubMap, err := structToMap(sub.TiSub)
	if err != nil {
		logger.CtxLog.Errorf("SaveTiSub[af=%s sub=%s]: marshal TiSub: %+v", afID, sub.SubID, err)
		return
	}
	doc := map[string]interface{}{
		"afId":         afID,
		"subId":        sub.SubID,
		"notifCorreId": sub.NotifCorreID,
		"tiSub":        tiSubMap,
		"appSessId":    sub.AppSessID,
		"influId":      sub.InfluID,
	}
	filter := bson.M{"afId": afID, "subId": sub.SubID}
	if err := c.mongoStore.PutOne(tiSubColl, filter, doc); err != nil {
		logger.CtxLog.Errorf("SaveTiSub[af=%s sub=%s]: %+v", afID, sub.SubID, err)
	}
}

// DeleteTiSub removes a persisted Traffic Influence subscription record. Best
// effort, see SaveTiSub.
func (c *NefContext) DeleteTiSub(afID, subID string) {
	if !c.mongoReady {
		return
	}
	if err := c.mongoStore.DeleteOne(tiSubColl, bson.M{"afId": afID, "subId": subID}); err != nil {
		logger.CtxLog.Errorf("DeleteTiSub[af=%s sub=%s]: %+v", afID, subID, err)
	}
}

// SaveMonSub persists (upserts) a Monitoring Event subscription. Best effort, see
// SaveTiSub. CleanupTimer is intentionally not persisted — it's re-armed from
// MonSub.MonitorExpireTime at startup (see Processor.RearmMonitoringCleanupTimers).
func (c *NefContext) SaveMonSub(afID string, sub *AfMonitoringSubscription) {
	if !c.mongoReady || sub == nil {
		return
	}
	monSubMap, err := structToMap(sub.MonSub)
	if err != nil {
		logger.CtxLog.Errorf("SaveMonSub[af=%s sub=%s]: marshal MonSub: %+v", afID, sub.SubID, err)
		return
	}
	doc := map[string]interface{}{
		"afId":             afID,
		"subId":            sub.SubID,
		"notifCorreId":     sub.NotifCorreID,
		"monSub":           monSubMap,
		"amfSubId":         sub.AmfSubID,
		"remainingReports": sub.RemainingReports,
	}
	filter := bson.M{"afId": afID, "subId": sub.SubID}
	if err := c.mongoStore.PutOne(monSubColl, filter, doc); err != nil {
		logger.CtxLog.Errorf("SaveMonSub[af=%s sub=%s]: %+v", afID, sub.SubID, err)
	}
}

// DeleteMonSub removes a persisted Monitoring Event subscription record. Best
// effort, see SaveTiSub.
func (c *NefContext) DeleteMonSub(afID, subID string) {
	if !c.mongoReady {
		return
	}
	if err := c.mongoStore.DeleteOne(monSubColl, bson.M{"afId": afID, "subId": subID}); err != nil {
		logger.CtxLog.Errorf("DeleteMonSub[af=%s sub=%s]: %+v", afID, subID, err)
	}
}

// SavePfdTrans persists (upserts) a PFD Management transaction's AF-facing
// bookkeeping (transaction <-> appID set). The PFD payload itself is not
// duplicated here; it already survives a restart in UDR.
func (c *NefContext) SavePfdTrans(afID string, trans *AfPfdTransaction) {
	if !c.mongoReady || trans == nil {
		return
	}
	doc := map[string]interface{}{
		"afId":      afID,
		"transId":   trans.TransID,
		"extAppIds": trans.GetExtAppIDs(),
	}
	filter := bson.M{"afId": afID, "transId": trans.TransID}
	if err := c.mongoStore.PutOne(pfdTransColl, filter, doc); err != nil {
		logger.CtxLog.Errorf("SavePfdTrans[af=%s trans=%s]: %+v", afID, trans.TransID, err)
	}
}

// DeletePfdTrans removes a persisted PFD Management transaction record. Best
// effort, see SaveTiSub.
func (c *NefContext) DeletePfdTrans(afID, transID string) {
	if !c.mongoReady {
		return
	}
	if err := c.mongoStore.DeleteOne(pfdTransColl, bson.M{"afId": afID, "transId": transID}); err != nil {
		logger.CtxLog.Errorf("DeletePfdTrans[af=%s trans=%s]: %+v", afID, transID, err)
	}
}

// LoadPersistedState reconstructs c.afs (Subs/MonSubs/PfdTrans, and the per-AF and
// global ID counters that feed off them) from MongoDB. Called once from
// NewContext, before NEF starts serving traffic. It is a no-op if mongodb isn't
// configured/reachable, and best-effort per collection: a failure loading one
// subscription type is logged and does not block the others. The three
// collections are loaded concurrently so a slow/unreachable Mongo costs at most
// one collection's worth of latency at startup, not the sum of all three.
//
// Monitoring Event CleanupTimers are deliberately left nil here — rearming them
// needs Consumer()/AMF access this package doesn't have; see
// Processor.RearmMonitoringCleanupTimers, called later during startup.
func (c *NefContext) LoadPersistedState() {
	if !c.mongoReady {
		return
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	var maxCorreID uint64
	bumpMaxCorreID := func(notifCorreID string) {
		n, err := strconv.ParseUint(notifCorreID, 10, 64)
		if err != nil {
			return
		}
		mu.Lock()
		if n > maxCorreID {
			maxCorreID = n
		}
		mu.Unlock()
	}

	wg.Add(3)
	go func() {
		defer wg.Done()
		if err := c.loadTiSubs(bumpMaxCorreID); err != nil {
			logger.CtxLog.Errorf("LoadPersistedState: traffic influence subs: %+v", err)
		}
	}()
	go func() {
		defer wg.Done()
		if err := c.loadMonSubs(bumpMaxCorreID); err != nil {
			logger.CtxLog.Errorf("LoadPersistedState: monitoring event subs: %+v", err)
		}
	}()
	go func() {
		defer wg.Done()
		if err := c.loadPfdTrans(); err != nil {
			logger.CtxLog.Errorf("LoadPersistedState: pfd transactions: %+v", err)
		}
	}()
	wg.Wait()

	c.mu.Lock()
	if maxCorreID > c.numCorreID {
		c.numCorreID = maxCorreID
	}
	c.mu.Unlock()
}

func (c *NefContext) loadTiSubs(bumpMaxCorreID func(string)) error {
	docs, err := c.mongoStore.GetMany(tiSubColl, bson.M{})
	if err != nil {
		return err
	}
	for _, doc := range docs {
		afID, _ := doc["afId"].(string)
		subID, _ := doc["subId"].(string)
		notifCorreID, _ := doc["notifCorreId"].(string)
		if afID == "" || subID == "" {
			continue
		}

		var tiSub models.Nef_TrafInfl_TrafficInfluSub
		if err := mapToStruct(doc["tiSub"], &tiSub); err != nil {
			logger.CtxLog.Errorf("loadTiSubs[af=%s sub=%s]: %+v", afID, subID, err)
			continue
		}
		appSessID, _ := doc["appSessId"].(string)
		influID, _ := doc["influId"].(string)

		af := c.GetOrCreateAf(afID)
		afSub := &AfSubscription{
			SubID:        subID,
			TiSub:        &tiSub,
			AppSessID:    appSessID,
			InfluID:      influID,
			NotifCorreID: notifCorreID,
			Log:          af.Log.WithField(logger.FieldSubID, fmt.Sprintf("SUB:%s", subID)),
		}

		af.Mu.Lock()
		af.Subs[subID] = afSub
		if n, err := strconv.ParseUint(subID, 10, 64); err == nil && n > af.NumSubscID {
			af.NumSubscID = n
		}
		af.Mu.Unlock()

		bumpMaxCorreID(notifCorreID)
	}
	return nil
}

func (c *NefContext) loadMonSubs(bumpMaxCorreID func(string)) error {
	docs, err := c.mongoStore.GetMany(monSubColl, bson.M{})
	if err != nil {
		return err
	}
	for _, doc := range docs {
		afID, _ := doc["afId"].(string)
		subID, _ := doc["subId"].(string)
		notifCorreID, _ := doc["notifCorreId"].(string)
		if afID == "" || subID == "" {
			continue
		}

		var monSub models.Nef_MonEvt_MonitoringEventSubscription
		if err := mapToStruct(doc["monSub"], &monSub); err != nil {
			logger.CtxLog.Errorf("loadMonSubs[af=%s sub=%s]: %+v", afID, subID, err)
			continue
		}
		amfSubID, _ := doc["amfSubId"].(string)
		remainingReports := toInt32(doc["remainingReports"])

		af := c.GetOrCreateAf(afID)
		monSubCtx := &AfMonitoringSubscription{
			SubID:            subID,
			MonSub:           &monSub,
			AmfSubID:         amfSubID,
			NotifCorreID:     notifCorreID,
			RemainingReports: remainingReports,
			Log:              af.Log.WithField(logger.FieldSubID, fmt.Sprintf("MONSUB:%s", subID)),
		}

		af.Mu.Lock()
		af.MonSubs[subID] = monSubCtx
		if n, err := strconv.ParseUint(subID, 10, 64); err == nil && n > af.NumMonSubscID {
			af.NumMonSubscID = n
		}
		af.Mu.Unlock()

		bumpMaxCorreID(notifCorreID)
	}
	return nil
}

func (c *NefContext) loadPfdTrans() error {
	docs, err := c.mongoStore.GetMany(pfdTransColl, bson.M{})
	if err != nil {
		return err
	}
	for _, doc := range docs {
		afID, _ := doc["afId"].(string)
		transID, _ := doc["transId"].(string)
		if afID == "" || transID == "" {
			continue
		}

		extAppIDs := make(map[string]struct{})
		for _, appID := range toStringSlice(doc["extAppIds"]) {
			extAppIDs[appID] = struct{}{}
		}

		af := c.GetOrCreateAf(afID)
		afPfdTr := &AfPfdTransaction{
			TransID:   transID,
			ExtAppIDs: extAppIDs,
			Log:       af.Log.WithField(logger.FieldPfdTransID, fmt.Sprintf("PFDT:%s", transID)),
		}

		af.Mu.Lock()
		af.PfdTrans[transID] = afPfdTr
		if n, err := strconv.ParseUint(transID, 10, 64); err == nil && n > af.NumTransID {
			af.NumTransID = n
		}
		af.Mu.Unlock()
	}
	return nil
}
