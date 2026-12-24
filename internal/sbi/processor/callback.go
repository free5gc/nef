package processor

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/free5gc/nef/internal/logger"
	"github.com/free5gc/openapi"
	"github.com/free5gc/openapi/models"
	"github.com/free5gc/util/metrics/sbi"
	"github.com/gin-gonic/gin"
)

var afCallbackHTTPClient = &http.Client{}

func (p *Processor) SmfNotification(
	c *gin.Context,
	eeNotif *models.Smf_EvtExpos_NsmfEventExposureNotification,
) {
	logger.TrafInfluLog.Infof("SmfNotification - NotifId[%s]", eeNotif.NotifId)

	af, sub := p.Context().FindAfSub(eeNotif.NotifId)
	if sub == nil {
		pd := openapi.ProblemDetailsDataNotFound("Subscription is not found")
		c.Set(sbi.IN_PB_DETAILS_CTX_STR, pd.Cause)
		c.JSON(http.StatusNotFound, pd)
		return
	}

	if eeNotif.AckUri != "" {
		// The northbound ack URI must point to an NEF relay, which is not implemented.
		pd := models.ProblemDetails{Status: http.StatusNotImplemented, Detail: afAcknowledgementUnsupported}
		c.JSON(http.StatusNotImplemented, pd)
		return
	}

	af.Mu.RLock()
	notifDestination := ""
	afTransID := ""
	if sub.TiSub != nil {
		notifDestination = sub.TiSub.NotificationDestination
		afTransID = sub.TiSub.AfTransId
	}
	af.Mu.RUnlock()

	if notifDestination == "" {
		pd := openapi.ProblemDetailsSystemFailure("AF notification destination is empty")
		c.Set(sbi.IN_PB_DETAILS_CTX_STR, pd.Cause)
		c.JSON(http.StatusInternalServerError, pd)
		return
	}

	// Validate the entire batch before sending any event. The Release 17
	// northbound schema requires dnaiChgType for UP path notifications.
	for _, event := range eeNotif.EventNotifs {
		if event.Event == models.Smf_EvtExpos_SmfEvent_UP_PATH_CH && event.DnaiChgType == "" {
			pd := openapi.ProblemDetailsMalformedReqSyntax("Missing dnaiChgType in UP path change event")
			c.Set(sbi.IN_PB_DETAILS_CTX_STR, pd.Cause)
			c.JSON(int(pd.Status), pd)
			return
		}
	}

	for _, event := range eeNotif.EventNotifs {
		if event.Event != models.Smf_EvtExpos_SmfEvent_UP_PATH_CH {
			continue
		}
		// TS 29.522 §5.4.3.3.4 defines a separate AF-facing payload for each event.
		notification := models.Nef_TrafInfl_EventNotification{
			AfTransId:          afTransID,
			SubscribedEvent:    models.Nef_TrafInfl_SubscribedEvent_UP_PATH_CHANGE,
			DnaiChgType:        event.DnaiChgType,
			SourceTrafficRoute: event.SourceTraRouting,
			TargetTrafficRoute: event.TargetTraRouting,
			SourceDnai:         event.SourceDnai,
			TargetDnai:         event.TargetDnai,
			Gpsi:               event.Gpsi,
			SrcUeIpv4Addr:      event.SourceUeIpv4Addr,
			SrcUeIpv6Prefix:    event.SourceUeIpv6Prefix,
			TgtUeIpv4Addr:      event.TargetUeIpv4Addr,
			TgtUeIpv6Prefix:    event.TargetUeIpv6Prefix,
			UeMac:              event.UeMac,
		}
		if err := postNotificationToAf(notifDestination, notification, c.Request.Context()); err != nil {
			logger.TrafInfluLog.Errorf("Forward SMF notification to AF failed: %v", err)
			pd := openapi.ProblemDetailsSystemFailure(err.Error())
			c.Set(sbi.IN_PB_DETAILS_CTX_STR, pd.Cause)
			c.JSON(http.StatusBadGateway, pd)
			return
		}
	}

	c.Status(http.StatusNoContent)
}

// AmfEventNotification handles a Namf_EventExposure notification and forwards it, translated
// into the AF-facing NefMonitoringNotification shape, to the AF's notificationDestination.
func (p *Processor) AmfEventNotification(
	c *gin.Context,
	notif *models.Amf_EvtExpos_AmfEventNotification,
) {
	logger.SBILog.Infof("AmfEventNotification - NotifyCorrelationId[%s]", notif.NotifyCorrelationId)

	af, monSub := p.Context().FindAfMonSub(notif.NotifyCorrelationId)
	if monSub == nil {
		pd := openapi.ProblemDetailsDataNotFound("Subscription is not found")
		c.Set(sbi.IN_PB_DETAILS_CTX_STR, pd.Cause)
		c.JSON(http.StatusNotFound, pd)
		return
	}

	// Gate: under a single write-lock, re-validate map membership (handles concurrent
	// exhaustion), check expiry, and decrement RemainingReports before forwarding so two
	// concurrent notifications with maxReports=1 cannot both pass through.
	af.Mu.Lock()

	if _, active := af.MonSubs[monSub.SubID]; !active {
		// Subscription already removed by a concurrent notification or DELETE.
		af.Mu.Unlock()
		c.Status(http.StatusNoContent)
		return
	}

	var monSubCopy models.Nef_MonEvt_MonitoringEventSubscription
	if monSub.MonSub != nil {
		monSubCopy = *monSub.MonSub
	}

	if monSubCopy.MonitorExpireTime != nil && time.Now().UTC().After(*monSubCopy.MonitorExpireTime) {
		if monSub.CleanupTimer != nil {
			monSub.CleanupTimer.Stop()
		}
		delete(af.MonSubs, monSub.SubID)
		expiredAmfSubID := monSub.AmfSubID
		af.Mu.Unlock()
		p.Context().DeleteMonSub(af.AfID, monSub.SubID)
		monSub.Log.Infoln("Monitoring subscription expired; removed")
		p.cleanupAmfSubscription(monSub.Log, expiredAmfSubID)
		c.Status(http.StatusNoContent)
		return
	}

	// Decrement before forwarding; 0 means no per-report limit was set.
	var exhaustedAmfSubID string
	decremented := false
	if monSub.RemainingReports > 0 {
		decremented = true
		monSub.RemainingReports--
		if monSub.RemainingReports == 0 {
			if monSub.CleanupTimer != nil {
				monSub.CleanupTimer.Stop()
			}
			delete(af.MonSubs, monSub.SubID)
			exhaustedAmfSubID = monSub.AmfSubID
			monSub.Log.Infoln("Monitoring subscription exhausted (max reports reached); removed")
		}
	}

	notifDestination := monSubCopy.NotificationDestination
	af.Mu.Unlock()

	// Persist the decremented RemainingReports (or the deletion) so a restart can't
	// resurrect a stale count and let the AF receive more reports than it asked for.
	if exhaustedAmfSubID != "" {
		p.Context().DeleteMonSub(af.AfID, monSub.SubID)
	} else if decremented {
		p.Context().SaveMonSub(af.AfID, monSub)
	}

	// Ensure the orphaned AMF subscription is deleted on all exit paths (success, token
	// failure, or forward failure) — the local entry was already removed under af.Mu above.
	defer func() {
		if exhaustedAmfSubID != "" {
			p.cleanupAmfSubscription(monSub.Log, exhaustedAmfSubID)
		}
	}()

	if notifDestination == "" {
		pd := openapi.ProblemDetailsSystemFailure("AF notification destination is empty")
		c.Set(sbi.IN_PB_DETAILS_CTX_STR, pd.Cause)
		c.JSON(http.StatusInternalServerError, pd)
		return
	}

	reports := make([]models.Nef_MonEvt_MonitoringEventReport, 0, len(notif.ReportList))
	for _, r := range notif.ReportList {
		reports = append(reports, models.Nef_MonEvt_MonitoringEventReport{
			ExternalId:     monSubCopy.ExternalId,
			Msisdn:         monSubCopy.Msisdn,
			MonitoringType: monSubCopy.MonitoringType,
			EventTime:      r.TimeStamp,
			LocationInfo:   toLocationInfo(r.Location),
			// LossOfConnectReason intentionally left unset: AMF's internal
			// LossOfConnectivityReason has no defined mapping onto the TS 29.336 cause
			// codes this field expects.
		})
	}
	monNotif := &models.Nef_MonEvt_MonitoringNotification{
		Subscription:           monSubCopy.Self,
		MonitoringEventReports: reports,
	}

	if err := postNotificationToAf(notifDestination, monNotif, c.Request.Context()); err != nil {
		logger.SBILog.Errorf("Forward AMF event notification to AF failed: %v", err)
		pd := openapi.ProblemDetailsSystemFailure(err.Error())
		c.Set(sbi.IN_PB_DETAILS_CTX_STR, pd.Cause)
		c.JSON(http.StatusBadGateway, pd)
		return
	}

	c.Status(http.StatusNoContent)
}

// toLocationInfo converts AMF's internal (TS 29.571) UserLocation into the AF-facing
// (TS 29.122) LocationInfo shape used by MonitoringEventReport. Only NR and E-UTRA
// locations are mapped; the other UserLocation variants (N3GA/UTRA/GERA) are not yet
// supported by AMF's LOCATION_REPORT event.
func toLocationInfo(loc *models.UserLocation) *models.Nef_MonEvt_LocationInfo {
	if loc == nil {
		return nil
	}

	switch {
	case loc.NrLocation != nil:
		nr := loc.NrLocation
		info := &models.Nef_MonEvt_LocationInfo{
			AgeOfLocationInfo: nr.AgeOfLocationInformation,
		}
		if nr.Ncgi != nil {
			info.CellId = nr.Ncgi.NrCellId
			info.PlmnId = plmnIdString(nr.Ncgi.PlmnId)
		}
		if nr.Tai != nil {
			info.TrackingAreaId = nr.Tai.Tac
			if info.PlmnId == "" {
				info.PlmnId = plmnIdString(nr.Tai.PlmnId)
			}
		}
		return info
	case loc.EutraLocation != nil:
		eutra := loc.EutraLocation
		info := &models.Nef_MonEvt_LocationInfo{
			AgeOfLocationInfo: eutra.AgeOfLocationInformation,
		}
		if eutra.Ecgi != nil {
			info.CellId = eutra.Ecgi.EutraCellId
			info.PlmnId = plmnIdString(eutra.Ecgi.PlmnId)
		}
		if eutra.Tai != nil {
			info.TrackingAreaId = eutra.Tai.Tac
			if info.PlmnId == "" {
				info.PlmnId = plmnIdString(eutra.Tai.PlmnId)
			}
		}
		return info
	default:
		return nil
	}
}

func plmnIdString(id *models.PlmnId) string {
	if id == nil {
		return ""
	}
	return id.Mcc + "-" + id.Mnc
}

func postNotificationToAf(
	notifDestination string,
	body interface{},
	requestCtx context.Context,
) error {
	contentType, reqBody, err := openapi.Serialize(body, "application/json")
	if err != nil {
		return fmt.Errorf("serialize notification failed: %w", err)
	}
	if requestCtx == nil {
		requestCtx = context.Background()
	}

	httpReq, err := http.NewRequestWithContext(requestCtx, http.MethodPost, notifDestination, bytes.NewReader(reqBody))
	if err != nil {
		return fmt.Errorf("create AF callback request failed: %w", err)
	}
	httpReq.Header.Set("Content-Type", contentType)

	httpRsp, err := afCallbackHTTPClient.Do(httpReq)
	if err != nil {
		return fmt.Errorf("send AF callback failed: %w", err)
	}
	defer func() {
		if _, copyErr := io.Copy(io.Discard, httpRsp.Body); copyErr != nil {
			logger.TrafInfluLog.Warnf("drain AF callback response body failed: %v", copyErr)
		}
		if closeErr := httpRsp.Body.Close(); closeErr != nil {
			logger.TrafInfluLog.Warnf("close AF callback response body failed: %v", closeErr)
		}
	}()

	if httpRsp.StatusCode < http.StatusOK || httpRsp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("AF callback returned status code %d", httpRsp.StatusCode)
	}

	return nil
}

// Configure once during NF initialization, before accepting callbacks.
func configureAFCallbackHTTPClient(verify bool) {
	afCallbackHTTPClient = &http.Client{Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
		TLSClientConfig:       &tls.Config{InsecureSkipVerify: !verify}, // #nosec G402 -- NF configuration
	}}
}
