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
	var expiredAmfSubIDs []string
	monSubs := make([]models.Nef_MonEvt_MonitoringEventSubscription, 0, len(af.MonSubs))
	for id, sub := range af.MonSubs {
		if sub.Pending {
			continue
		}
		if sub.MonSub.MonitorExpireTime != nil && now.After(*sub.MonSub.MonitorExpireTime) {
			if sub.CleanupTimer != nil {
				sub.CleanupTimer.Stop()
			}
			expiredAmfSubIDs = append(expiredAmfSubIDs, sub.AmfSubID)
			delete(af.MonSubs, id)
			sub.Log.Infoln("Monitoring subscription expired on GET; removed")
		} else {
			monSubs = append(monSubs, *sub.MonSub)
		}
	}
	af.Mu.Unlock()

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

	// AMF can notify before its create response arrives. Publish the correlation
	// ID first, but keep the provisional subscription out of AF reads and deletes.
	af.Mu.Lock()
	monSubCtx := af.NewMonSub(correID, monSub)
	monSub.Self = p.genMonitoringEventSubURI(afID, monSubCtx.SubID)
	monSubCtx.Pending = true
	af.MonSubs[monSubCtx.SubID] = monSubCtx
	af.Mu.Unlock()

	amfSubID, pd, err := p.Consumer().CreateEventSubscription(
		supi, []models.Amf_EvtExpos_AmfEventType{amfEventType}, p.genAmfEventNotifyUri(), notifCorreID,
		monSub.MaximumNumberOfReports, monSub.MonitorExpireTime)
	if pd != nil || err != nil {
		af.Mu.Lock()
		if af.MonSubs[monSubCtx.SubID] == monSubCtx {
			delete(af.MonSubs, monSubCtx.SubID)
		}
		af.Mu.Unlock()
	}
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
	// A one-shot notification may already have consumed the subscription.
	// Only now do we have the AMF ID needed to clean up the remote resource.
	expiry := monSub.MonitorExpireTime
	if af.MonSubs[monSubCtx.SubID] != monSubCtx || (expiry != nil && !time.Now().Before(*expiry)) {
		if af.MonSubs[monSubCtx.SubID] == monSubCtx {
			delete(af.MonSubs, monSubCtx.SubID)
		}
		af.Mu.Unlock()
		p.cleanupAmfSubscription(monSubCtx.Log, amfSubID)
	} else {
		monSubCtx.AmfSubID = amfSubID
		monSubCtx.Pending = false
		if expiry != nil {
			monSubCtx.CleanupTimer = time.AfterFunc(time.Until(*expiry), func() {
				af.Mu.Lock()
				if _, ok := af.MonSubs[monSubCtx.SubID]; !ok {
					af.Mu.Unlock()
					return // already removed by notification or DELETE
				}
				delete(af.MonSubs, monSubCtx.SubID)
				subAmfID := monSubCtx.AmfSubID
				af.Mu.Unlock()
				monSubCtx.Log.Infoln("Monitoring subscription expired (timer); removed")
				p.cleanupAmfSubscription(monSubCtx.Log, subAmfID)
			})
		}
		af.Mu.Unlock()
		af.Log.Infoln("Monitoring event subscription is added")
	}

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
	if !ok || monSubCtx.Pending {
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
	if !ok || sub.Pending {
		af.Mu.RUnlock()
		return nil, false
	}
	af.Mu.RUnlock()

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
	if amfSubID == "" {
		return // POST handles cleanup once the AMF ID is known.
	}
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
