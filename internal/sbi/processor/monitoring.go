package processor

import (
	"net/http"
	"net/url"
	"strconv"
	"time"

	nef_context "github.com/free5gc/nef/internal/context"
	"github.com/free5gc/nef/internal/logger"
	"github.com/free5gc/nef/pkg/factory"
	"github.com/free5gc/openapi"
	"github.com/free5gc/openapi/models"
	"github.com/free5gc/util/metrics/sbi"
	"github.com/gin-gonic/gin"
	"github.com/sirupsen/logrus"
)

// supportedMonitoringTypes are the monitoring types AMF's Namf_EventExposure already exposes.
// Other 3GPP-defined MonitoringType values (e.g. COMMUNICATION_FAILURE, which needs UDM's
// Nudm_EE) are not yet wired up.
var supportedMonitoringTypes = map[models.Nef_MonEvt_MonitoringType]models.Amf_EvtExpos_AmfEventType{
	models.Nef_MonEvt_MonitoringType_LOSS_OF_CONNECTIVITY: models.Amf_EvtExpos_AmfEventType_LOSS_OF_CONNECTIVITY,
	models.Nef_MonEvt_MonitoringType_UE_REACHABILITY:      models.Amf_EvtExpos_AmfEventType_REACHABILITY_REPORT,
	models.Nef_MonEvt_MonitoringType_LOCATION_REPORTING:   models.Amf_EvtExpos_AmfEventType_LOCATION_REPORT,
}

// GetMonitoringEventSubscriptions Read all monitoring event subscriptions for a given AF
// 3GPP TS 29.122 (reused by TS 29.522 for 5GS) Release 17
func (p *Processor) GetMonitoringEventSubscriptions(
	c *gin.Context,
	afID string,
) {
	logger.SBILog.Infof("GetMonitoringEventSubscriptions - afID[%s]", afID)

	af := p.Context().GetAf(afID)
	if af == nil {
		pd := openapi.ProblemDetailsDataNotFound("AF is not found")
		c.Set(sbi.IN_PB_DETAILS_CTX_STR, pd.Cause)
		c.JSON(int(pd.Status), pd)
		return
	}

	af.Mu.Lock()

	now := time.Now().UTC()
	var expiredSubIDs, expiredAmfSubIDs []string
	monSubs := make([]models.Nef_MonEvt_MonitoringEventSubscription, 0, len(af.MonSubs))
	for id, sub := range af.MonSubs {
		if sub.MonSub.MonitorExpireTime != nil && now.After(*sub.MonSub.MonitorExpireTime) {
			if sub.CleanupTimer != nil {
				sub.CleanupTimer.Stop()
			}
			expiredSubIDs = append(expiredSubIDs, id)
			expiredAmfSubIDs = append(expiredAmfSubIDs, sub.AmfSubID)
			delete(af.MonSubs, id)
			sub.Log.Infoln("Monitoring subscription expired on GET; removed")
		} else {
			monSubs = append(monSubs, *sub.MonSub)
		}
	}
	af.Mu.Unlock()

	for _, subID := range expiredSubIDs {
		p.Context().DeleteMonSub(afID, subID)
	}
	for _, amfSubID := range expiredAmfSubIDs {
		p.cleanupAmfSubscription(af.Log, amfSubID)
	}

	c.JSON(http.StatusOK, &monSubs)
}

// PostMonitoringEventSubscription Create a new monitoring event subscription
// 3GPP TS 29.122 (reused by TS 29.522 for 5GS) Release 17
func (p *Processor) PostMonitoringEventSubscription(
	c *gin.Context,
	afID string,
	monSub *models.Nef_MonEvt_MonitoringEventSubscription,
) {
	logger.SBILog.Infof("PostMonitoringEventSubscription - afID[%s]", afID)

	amfEventType, problemDetails := validateMonitoringEventData(monSub)
	if problemDetails != nil {
		c.Set(sbi.IN_PB_DETAILS_CTX_STR, problemDetails.Cause)
		c.JSON(int(problemDetails.Status), problemDetails)
		return
	}

	nefCtx := p.Context()
	af := nefCtx.GetOrCreateAf(afID)

	// correID and the UDM/AMF calls below intentionally run without af.Mu held: they involve
	// synchronous outbound network I/O (NRF discovery + UDM + AMF), and holding a per-AF lock
	// across that would stall unrelated GET/DELETE/callback traffic for the same AF. Calling
	// nefCtx.NewCorreID() here (rather than under af.Mu) also avoids a lock-order inversion
	// with the notification path (FindAfMonSub locks nefCtx.mu then af.Mu); af.Mu below never
	// needs to acquire nefCtx.mu while held, so the two locks are never nested in either order.
	correID := nefCtx.NewCorreID()
	notifCorreID := strconv.FormatUint(correID, 10)

	// AMF's event-subscription lookup only matches by Supi, not Gpsi (it never resolves
	// GPSI itself), so NEF must resolve the AF-facing GPSI to a SUPI first via Nudm_SDM.
	gpsi := buildGpsi(monSub.ExternalId, monSub.Msisdn)
	supi, pd, err := p.Consumer().GetSupiFromGpsi(gpsi)
	switch {
	case pd != nil:
		c.Set(sbi.IN_PB_DETAILS_CTX_STR, pd.Cause)
		c.JSON(int(pd.Status), pd)
		return
	case err != nil:
		problemDetails := &models.ProblemDetails{
			Status: http.StatusInternalServerError,
			Detail: "Query to UDM failed",
		}
		c.Set(sbi.IN_PB_DETAILS_CTX_STR, problemDetails.Cause)
		c.JSON(int(problemDetails.Status), problemDetails)
		return
	}

	amfSubID, pd, err := p.Consumer().CreateEventSubscription(
		supi, []models.Amf_EvtExpos_AmfEventType{amfEventType}, p.genAmfEventNotifyUri(), notifCorreID,
		monSub.MaximumNumberOfReports, monSub.MonitorExpireTime)
	switch {
	case pd != nil:
		c.Set(sbi.IN_PB_DETAILS_CTX_STR, pd.Cause)
		c.JSON(int(pd.Status), pd)
		return
	case err != nil:
		problemDetails := &models.ProblemDetails{
			Status: http.StatusInternalServerError,
			Detail: "Query to AMF failed",
		}
		c.Set(sbi.IN_PB_DETAILS_CTX_STR, problemDetails.Cause)
		c.JSON(int(problemDetails.Status), problemDetails)
		return
	}

	af.Mu.Lock()
	monSubCtx := af.NewMonSub(correID, monSub)
	monSubCtx.AmfSubID = amfSubID
	af.MonSubs[monSubCtx.SubID] = monSubCtx
	af.Log.Infoln("Monitoring event subscription is added")
	p.armMonSubCleanupTimer(afID, af, monSubCtx)
	af.Mu.Unlock()
	p.Context().SaveMonSub(afID, monSubCtx)

	monSub.Self = p.genMonitoringEventSubURI(afID, monSubCtx.SubID)
	headers := map[string][]string{
		"Location": {monSub.Self},
	}
	for hdrName, hdrValues := range headers {
		for _, hdrValue := range hdrValues {
			c.Header(hdrName, hdrValue)
		}
	}
	c.JSON(http.StatusCreated, monSub)
}

// GetIndividualMonitoringEventSubscription Read an individual monitoring event subscription
// 3GPP TS 29.122 (reused by TS 29.522 for 5GS) Release 17
func (p *Processor) GetIndividualMonitoringEventSubscription(
	c *gin.Context,
	afID, subID string,
) {
	logger.SBILog.Infof("GetIndividualMonitoringEventSubscription - afID[%s], subID[%s]", afID, subID)

	af := p.Context().GetAf(afID)
	if af == nil {
		pd := openapi.ProblemDetailsDataNotFound("AF is not found")
		c.Set(sbi.IN_PB_DETAILS_CTX_STR, pd.Cause)
		c.JSON(int(pd.Status), pd)
		return
	}

	af.Mu.Lock()

	monSubCtx, ok := af.MonSubs[subID]
	if !ok {
		af.Mu.Unlock()
		pd := openapi.ProblemDetailsDataNotFound("Subscription is not found")
		c.Set(sbi.IN_PB_DETAILS_CTX_STR, pd.Cause)
		c.JSON(int(pd.Status), pd)
		return
	}

	if monSubCtx.MonSub.MonitorExpireTime != nil && time.Now().UTC().After(*monSubCtx.MonSub.MonitorExpireTime) {
		if monSubCtx.CleanupTimer != nil {
			monSubCtx.CleanupTimer.Stop()
		}
		delete(af.MonSubs, subID)
		expiredAmfSubID := monSubCtx.AmfSubID
		af.Mu.Unlock()
		p.Context().DeleteMonSub(afID, subID)
		monSubCtx.Log.Infoln("Monitoring subscription expired on GET; removed")
		p.cleanupAmfSubscription(monSubCtx.Log, expiredAmfSubID)
		pd := openapi.ProblemDetailsDataNotFound("Subscription is not found")
		c.Set(sbi.IN_PB_DETAILS_CTX_STR, pd.Cause)
		c.JSON(int(pd.Status), pd)
		return
	}

	result := monSubCtx.MonSub
	af.Mu.Unlock()
	c.JSON(http.StatusOK, result)
}

// DeleteIndividualMonitoringEventSubscription Delete an individual monitoring event subscription
// 3GPP TS 29.122 (reused by TS 29.522 for 5GS) Release 17
func (p *Processor) DeleteIndividualMonitoringEventSubscription(
	c *gin.Context,
	afID, subID string,
) {
	logger.SBILog.Infof("DeleteIndividualMonitoringEventSubscription - afID[%s], subID[%s]", afID, subID)

	af := p.Context().GetAf(afID)
	if af == nil {
		pd := openapi.ProblemDetailsDataNotFound("AF is not found")
		c.Set(sbi.IN_PB_DETAILS_CTX_STR, pd.Cause)
		c.JSON(int(pd.Status), pd)
		return
	}

	monSubCtx, ok := lockMonitoringSubscription(af, subID)
	if !ok {
		pd := openapi.ProblemDetailsDataNotFound("Subscription is not found")
		c.Set(sbi.IN_PB_DETAILS_CTX_STR, pd.Cause)
		c.JSON(int(pd.Status), pd)
		return
	}
	defer monSubCtx.OpMu.Unlock()

	af.Mu.RLock()
	amfSubID := monSubCtx.AmfSubID
	af.Mu.RUnlock()

	pd, err := p.Consumer().DeleteEventSubscription(amfSubID)
	switch {
	case pd != nil:
		c.Set(sbi.IN_PB_DETAILS_CTX_STR, pd.Cause)
		c.JSON(int(pd.Status), pd)
		return
	case err != nil:
		problemDetails := &models.ProblemDetails{
			Status: http.StatusInternalServerError,
			Detail: "Query to AMF failed",
		}
		c.Set(sbi.IN_PB_DETAILS_CTX_STR, problemDetails.Cause)
		c.JSON(int(problemDetails.Status), problemDetails)
		return
	}

	af.Mu.Lock()
	if monSubCtx.CleanupTimer != nil {
		monSubCtx.CleanupTimer.Stop()
	}
	delete(af.MonSubs, subID)
	af.Mu.Unlock()
	p.Context().DeleteMonSub(afID, subID)
	c.Status(http.StatusNoContent)
}

// lockMonitoringSubscription locks the subscription for mutation.
// OpMu is acquired outside af.Mu, then map membership is revalidated.
func lockMonitoringSubscription(
	af *nef_context.AfData,
	subID string,
) (*nef_context.AfMonitoringSubscription, bool) {
	af.Mu.RLock()
	sub, ok := af.MonSubs[subID]
	af.Mu.RUnlock()
	if !ok {
		return nil, false
	}

	sub.OpMu.Lock()

	af.Mu.RLock()
	current, ok := af.MonSubs[subID]
	af.Mu.RUnlock()
	if !ok || current != sub {
		sub.OpMu.Unlock()
		return nil, false
	}

	return sub, true
}

// armMonSubCleanupTimer arms monSubCtx.CleanupTimer to fire at
// MonSub.MonitorExpireTime, removing the subscription locally and on AMF when it
// does. Must be called with af.Mu held. Used both when a subscription is first
// created and when reloading persisted state after a restart (via
// RearmMonitoringCleanupTimers), so the two paths can't drift out of sync.
func (p *Processor) armMonSubCleanupTimer(
	afID string, af *nef_context.AfData, monSubCtx *nef_context.AfMonitoringSubscription,
) {
	if monSubCtx.MonSub.MonitorExpireTime == nil {
		return
	}
	d := time.Until(*monSubCtx.MonSub.MonitorExpireTime)
	if d <= 0 {
		return
	}
	monSubCtx.CleanupTimer = time.AfterFunc(d, func() {
		af.Mu.Lock()
		if _, ok := af.MonSubs[monSubCtx.SubID]; !ok {
			af.Mu.Unlock()
			return // already removed by notification or DELETE
		}
		delete(af.MonSubs, monSubCtx.SubID)
		subAmfID := monSubCtx.AmfSubID
		af.Mu.Unlock()
		p.Context().DeleteMonSub(afID, monSubCtx.SubID)
		monSubCtx.Log.Infoln("Monitoring subscription expired (timer); removed")
		p.cleanupAmfSubscription(monSubCtx.Log, subAmfID)
	})
}

// RearmMonitoringCleanupTimers re-establishes in-process cleanup timers for every
// Monitoring Event subscription LoadPersistedState reconstructed from MongoDB at
// startup (CleanupTimer itself is never persisted; see internal/context/persistence.go).
// Must run after Consumer()/Processor() are both constructed, since an
// already-expired subscription needs an AMF delete call that LoadPersistedState
// (in internal/context, with no Consumer access) can't make itself. Called once
// from pkg/service/init.go.
func (p *Processor) RearmMonitoringCleanupTimers() {
	for _, af := range p.Context().AllAfs() {
		af.Mu.Lock()
		var expired []*nef_context.AfMonitoringSubscription
		for subID, monSubCtx := range af.MonSubs {
			if monSubCtx.MonSub.MonitorExpireTime != nil &&
				time.Now().UTC().After(*monSubCtx.MonSub.MonitorExpireTime) {
				expired = append(expired, monSubCtx)
				delete(af.MonSubs, subID)
				continue
			}
			p.armMonSubCleanupTimer(af.AfID, af, monSubCtx)
		}
		af.Mu.Unlock()

		for _, monSubCtx := range expired {
			p.Context().DeleteMonSub(af.AfID, monSubCtx.SubID)
			monSubCtx.Log.Infoln("Monitoring subscription expired while NEF was down; removed")
			p.cleanupAmfSubscription(monSubCtx.Log, monSubCtx.AmfSubID)
		}
	}
}

func validateMonitoringEventData(
	monSub *models.Nef_MonEvt_MonitoringEventSubscription,
) (models.Amf_EvtExpos_AmfEventType, *models.ProblemDetails) {
	if monSub.NotificationDestination == "" {
		return "", openapi.ProblemDetailsMalformedReqSyntax("Missing notificationDestination")
	}

	parsedNotificationDestination, err := url.ParseRequestURI(monSub.NotificationDestination)
	if err != nil || parsedNotificationDestination.Scheme == "" || parsedNotificationDestination.Host == "" {
		return "", openapi.ProblemDetailsMalformedReqSyntax("Invalid notificationDestination")
	}

	// TS29.122 allows identifying the target UE by externalId, msisdn, ipv4Addr or ipv6Addr.
	// v1 only supports externalId/msisdn: AMF's Namf_EventExposure subscription is keyed by
	// Gpsi (extid-/msisdn- prefixed), which has no IP-address form, so an IP-only request
	// cannot be forwarded to AMF.
	if monSub.ExternalId == "" && monSub.Msisdn == "" {
		if monSub.Ipv4Addr != "" || monSub.Ipv6Addr != "" {
			return "", openapi.
				ProblemDetailsMalformedReqSyntax(
					"Ipv4Addr/Ipv6Addr-only target identification is not yet supported; provide ExternalId or Msisdn")
		}
		return "", openapi.ProblemDetailsMalformedReqSyntax("Missing one of ExternalId, Msisdn")
	}

	amfEventType, ok := supportedMonitoringTypes[monSub.MonitoringType]
	if !ok {
		return "", openapi.
			ProblemDetailsMalformedReqSyntax("Unsupported or missing monitoringType")
	}

	// TS29.122: at least one of maximumNumberOfReports or monitorExpireTime shall be present.
	if monSub.MaximumNumberOfReports == 0 && monSub.MonitorExpireTime == nil {
		return "", openapi.
			ProblemDetailsMalformedReqSyntax("Missing one of MaximumNumberOfReports, MonitorExpireTime")
	}

	if monSub.ImmediateRep {
		return "", openapi.ProblemDetailsMalformedReqSyntax("immediateRep is not yet supported")
	}

	return amfEventType, nil
}

// buildGpsi formats an AF-facing target UE identifier as the GPSI string AMF expects
// (3GPP TS 23.003 clause 19.7.2 / clause 4.9.4 for external ID and MSISDN respectively).
func buildGpsi(externalId, msisdn string) string {
	if externalId != "" {
		return "extid-" + externalId
	}
	return "msisdn-" + msisdn
}

// cleanupAmfSubscription deletes an AMF-side subscription outside of any lock.
// On failure it retains the amfSubID by scheduling one retry after 30 s; if the
// retry also fails the amfSubID is logged at error level for operator intervention.
func (p *Processor) cleanupAmfSubscription(log *logrus.Entry, amfSubID string) {
	pd, err := p.Consumer().DeleteEventSubscription(amfSubID)
	if pd == nil && err == nil {
		return
	}
	log.Warnf("AMF subscription cleanup failed (amfSubID=%s pd=%v err=%v); scheduling retry in 30s", amfSubID, pd, err)
	time.AfterFunc(30*time.Second, func() {
		if pd2, err2 := p.Consumer().DeleteEventSubscription(amfSubID); pd2 != nil || err2 != nil {
			log.Errorf("AMF subscription cleanup retry failed, orphaned (amfSubID=%s pd=%v err=%v)", amfSubID, pd2, err2)
		}
	})
}

func (p *Processor) genMonitoringEventSubURI(
	afID, subscriptionId string,
) string {
	// E.g. https://localhost:29505/3gpp-monitoring-event/v1/{afId}/subscriptions/{subscriptionId}
	return p.Config().ServiceUri(factory.ServiceNefMonitoringEvent) + "/" + afID + "/subscriptions/" + subscriptionId
}

func (p *Processor) genAmfEventNotifyUri() string {
	return p.Config().ServiceUri(factory.ServiceNefCallback) + "/notification/amf-event"
}
