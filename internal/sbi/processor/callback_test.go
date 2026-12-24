package processor

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/free5gc/openapi"
	"github.com/free5gc/openapi/models"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestPostSmfEventExposureNotificationToAfOmitsAuthorization(t *testing.T) {
	openapi.InterceptInnerHttp2Client(t, false)
	originalClient := afCallbackHTTPClient
	t.Cleanup(func() { afCallbackHTTPClient = originalClient })

	afCallbackHTTPClient = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if got := req.Header.Get("Authorization"); got != "" {
			t.Fatalf("unexpected authorization header: %q", got)
		}
		return &http.Response{
			StatusCode: http.StatusNoContent,
			Body:       io.NopCloser(strings.NewReader("")),
			Header:     make(http.Header),
		}, nil
	})}

	tok := oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "token-for-af", TokenType: "Bearer"})
	tokenCtx := context.WithValue(context.Background(), openapi.ContextOAuth2, tok)

	eeNotif := &models.Smf_EvtExpos_NsmfEventExposureNotification{NotifId: "notif-1"}
	if err := postNotificationToAf("http://af.example.com/notify", eeNotif, tokenCtx); err != nil {
		t.Fatalf("post callback failed: %v", err)
	}
}

func TestPostNotificationToAfNon2xx(t *testing.T) {
	openapi.InterceptInnerHttp2Client(t, false)
	originalClient := afCallbackHTTPClient
	t.Cleanup(func() { afCallbackHTTPClient = originalClient })

	afCallbackHTTPClient = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusForbidden,
			Body:       io.NopCloser(strings.NewReader("forbidden")),
			Header:     make(http.Header),
		}, nil
	})}

	eeNotif := &models.Smf_EvtExpos_NsmfEventExposureNotification{NotifId: "notif-2"}
	err := postNotificationToAf("http://af.example.com/notify", eeNotif, context.TODO())
	if err == nil {
		t.Fatal("expected error when AF callback returns non-2xx")
	}
}

// newGinContext returns a fresh gin context backed by a ResponseRecorder.
func newGinContext(t *testing.T) (*gin.Context, *httptest.ResponseRecorder) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", nil)
	return c, w
}

// TestSmfNotification_NotifIdNotFound verifies that SmfNotification returns
// 404 when the NotifId has no matching subscription in NefContext.
func TestSmfNotification_NotifIdNotFound(t *testing.T) {
	openapi.InterceptInnerHttp2Client(t, false)
	c, w := newGinContext(t)

	notif := &models.Smf_EvtExpos_NsmfEventExposureNotification{NotifId: "unknown-corr-id"}
	nefApp.Processor().SmfNotification(c, notif)
	c.Writer.WriteHeaderNow()

	require.Equal(t, http.StatusNotFound, w.Code)
}

// TestSmfNotification_EmptyNotifDest verifies that SmfNotification returns
// 500 when the matching subscription has an empty notificationDestination.
func TestSmfNotification_EmptyNotifDest(t *testing.T) {
	openapi.InterceptInnerHttp2Client(t, false)
	nefCtx := nefApp.Context()
	af := nefCtx.NewAf("af-callback-test-1")
	af.Mu.Lock()
	correID := nefCtx.NewCorreID()
	tiSub := &models.Nef_TrafInfl_TrafficInfluSub{
		NotificationDestination: "", // intentionally empty
	}
	afSub := af.NewSub(correID, tiSub)
	af.Subs[afSub.SubID] = afSub
	nefCtx.AddAf(af)
	af.Mu.Unlock()
	defer func() {
		nefCtx.DeleteAf(af.AfID)
		nefCtx.ResetCorreID()
	}()

	c, w := newGinContext(t)
	notif := &models.Smf_EvtExpos_NsmfEventExposureNotification{NotifId: afSub.NotifCorreID}
	nefApp.Processor().SmfNotification(c, notif)
	c.Writer.WriteHeaderNow()

	require.Equal(t, http.StatusInternalServerError, w.Code)
}

// TestSmfNotification_SuccessfulForward verifies that SmfNotification forwards
// the notification to the AF and returns 204 when AF responds successfully.
func TestSmfNotification_SuccessfulForward(t *testing.T) {
	openapi.InterceptInnerHttp2Client(t, false)
	originalClient := afCallbackHTTPClient
	t.Cleanup(func() { afCallbackHTTPClient = originalClient })

	var afBodies []string
	afCallbackHTTPClient = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		require.Empty(t, req.Header.Get("Authorization"))
		require.Equal(t, http.MethodPost, req.Method)
		require.Equal(t, "application/json", req.Header.Get("Content-Type"))
		body, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		afBodies = append(afBodies, string(body))
		return &http.Response{
			StatusCode: http.StatusNoContent,
			Body:       io.NopCloser(strings.NewReader("")),
			Header:     make(http.Header),
		}, nil
	})}

	nefCtx := nefApp.Context()
	previous := nefCtx.OAuth2Required
	nefCtx.OAuth2Required = true
	t.Cleanup(func() { nefCtx.OAuth2Required = previous })
	af := nefCtx.NewAf("af-callback-test-2")
	af.Mu.Lock()
	correID := nefCtx.NewCorreID()
	tiSub := &models.Nef_TrafInfl_TrafficInfluSub{
		NotificationDestination: "http://af.example.com/notify",
		AfTransId:               "af-transaction-1",
	}
	afSub := af.NewSub(correID, tiSub)
	af.Subs[afSub.SubID] = afSub
	nefCtx.AddAf(af)
	af.Mu.Unlock()
	defer func() {
		nefCtx.DeleteAf(af.AfID)
		nefCtx.ResetCorreID()
	}()

	c, w := newGinContext(t)
	notif := &models.Smf_EvtExpos_NsmfEventExposureNotification{
		NotifId: afSub.NotifCorreID,
		EventNotifs: []models.Smf_EvtExpos_EventNotification{
			{
				Event:              models.Smf_EvtExpos_SmfEvent_UP_PATH_CH,
				Supi:               "imsi-001010000000001",
				Gpsi:               "msisdn-15551234567",
				PduSeId:            5,
				DnaiChgType:        models.DnaiChangeType_EARLY,
				SourceDnai:         "source",
				TargetDnai:         "target",
				SourceTraRouting:   &models.RouteToLocation{Dnai: "source"},
				TargetTraRouting:   &models.RouteToLocation{Dnai: "target"},
				SourceUeIpv4Addr:   "192.0.2.10",
				SourceUeIpv6Prefix: "2001:db8:1::/64",
				TargetUeIpv4Addr:   "192.0.2.11",
				TargetUeIpv6Prefix: "2001:db8:2::/64",
				UeMac:              "02-00-00-00-00-01",
			},
			{Event: models.Smf_EvtExpos_SmfEvent_PDU_SES_REL},
			{Event: models.Smf_EvtExpos_SmfEvent_UP_PATH_CH, DnaiChgType: models.DnaiChangeType_LATE},
		},
	}
	nefApp.Processor().SmfNotification(c, notif)
	c.Writer.WriteHeaderNow()

	require.Equal(t, http.StatusNoContent, w.Code)
	require.Len(t, afBodies, 2)
	require.JSONEq(t, `{
		"afTransId": "af-transaction-1",
		"subscribedEvent": "UP_PATH_CHANGE",
		"dnaiChgType": "EARLY",
		"sourceDnai": "source",
		"targetDnai": "target",
		"sourceTrafficRoute": {"dnai": "source"},
		"targetTrafficRoute": {"dnai": "target"},
		"gpsi": "msisdn-15551234567",
		"srcUeIpv4Addr": "192.0.2.10",
		"srcUeIpv6Prefix": "2001:db8:1::/64",
		"tgtUeIpv4Addr": "192.0.2.11",
		"tgtUeIpv6Prefix": "2001:db8:2::/64",
		"ueMac": "02-00-00-00-00-01"
	}`, afBodies[0])
	require.JSONEq(t,
		`{"afTransId":"af-transaction-1","subscribedEvent":"UP_PATH_CHANGE","dnaiChgType":"LATE"}`, afBodies[1])
}

func TestSmfNotification_BatchValidationAndDeliveryFailure(t *testing.T) {
	openapi.InterceptInnerHttp2Client(t, false)
	originalClient := afCallbackHTTPClient
	t.Cleanup(func() { afCallbackHTTPClient = originalClient })

	nefCtx := nefApp.Context()
	af := nefCtx.NewAf("af-callback-test-3")
	af.Mu.Lock()
	correID := nefCtx.NewCorreID()
	tiSub := &models.Nef_TrafInfl_TrafficInfluSub{
		NotificationDestination: "http://af.example.com/notify",
	}
	afSub := af.NewSub(correID, tiSub)
	af.Subs[afSub.SubID] = afSub
	nefCtx.AddAf(af)
	af.Mu.Unlock()
	defer func() {
		nefCtx.DeleteAf(af.AfID)
		nefCtx.ResetCorreID()
	}()

	valid := models.Smf_EvtExpos_EventNotification{
		Event:       models.Smf_EvtExpos_SmfEvent_UP_PATH_CH,
		DnaiChgType: models.DnaiChangeType_EARLY,
	}
	for _, tc := range []struct {
		name       string
		events     []models.Smf_EvtExpos_EventNotification
		wantStatus int
		wantPosts  int
	}{
		{"missing phase in second event", []models.Smf_EvtExpos_EventNotification{
			valid, {Event: models.Smf_EvtExpos_SmfEvent_UP_PATH_CH},
		}, http.StatusBadRequest, 0},
		{"unsupported event", []models.Smf_EvtExpos_EventNotification{
			{Event: models.Smf_EvtExpos_SmfEvent_PDU_SES_REL},
		}, http.StatusNoContent, 0},
		{
			"AF rejects second event",
			[]models.Smf_EvtExpos_EventNotification{valid, valid, valid},
			http.StatusBadGateway, 2,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			posts := 0
			afCallbackHTTPClient = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				posts++
				status := http.StatusNoContent
				if posts == 2 {
					status = http.StatusForbidden
				}
				return &http.Response{
					StatusCode: status,
					Body:       http.NoBody,
					Header:     make(http.Header),
				}, nil
			})}

			c, w := newGinContext(t)
			nefApp.Processor().SmfNotification(c, &models.Smf_EvtExpos_NsmfEventExposureNotification{
				NotifId:     afSub.NotifCorreID,
				EventNotifs: tc.events,
			})
			c.Writer.WriteHeaderNow()
			require.Equal(t, tc.wantStatus, w.Code)
			require.Equal(t, tc.wantPosts, posts)
		})
	}
}

// TestAmfEventNotification_NotifyCorrelationIdNotFound verifies that AmfEventNotification
// returns 404 when the NotifyCorrelationId has no matching monitoring subscription.
func TestAmfEventNotification_NotifyCorrelationIdNotFound(t *testing.T) {
	c, w := newGinContext(t)

	notif := &models.Amf_EvtExpos_AmfEventNotification{NotifyCorrelationId: "unknown-corr-id"}
	nefApp.Processor().AmfEventNotification(c, notif)
	c.Writer.WriteHeaderNow()

	require.Equal(t, http.StatusNotFound, w.Code)
}

// TestAmfEventNotification_EmptyNotifDest verifies that AmfEventNotification returns
// 500 when the matching subscription has an empty notificationDestination.
func TestAmfEventNotification_EmptyNotifDest(t *testing.T) {
	nefCtx := nefApp.Context()
	af := nefCtx.NewAf("af-amf-callback-test-1")
	af.Mu.Lock()
	correID := nefCtx.NewCorreID()
	monSub := &models.Nef_MonEvt_MonitoringEventSubscription{
		NotificationDestination: "", // intentionally empty
	}
	monSubCtx := af.NewMonSub(correID, monSub)
	af.MonSubs[monSubCtx.SubID] = monSubCtx
	nefCtx.AddAf(af)
	af.Mu.Unlock()
	defer func() {
		nefCtx.DeleteAf(af.AfID)
		nefCtx.ResetCorreID()
	}()

	c, w := newGinContext(t)
	notif := &models.Amf_EvtExpos_AmfEventNotification{NotifyCorrelationId: monSubCtx.NotifCorreID}
	nefApp.Processor().AmfEventNotification(c, notif)
	c.Writer.WriteHeaderNow()

	require.Equal(t, http.StatusInternalServerError, w.Code)
}

// TestAmfEventNotification_SuccessfulForward verifies that AmfEventNotification translates
// AMF's report into the AF-facing NefMonitoringNotification shape and forwards it, returning
// 204 when the AF responds successfully.
func TestAmfEventNotification_SuccessfulForward(t *testing.T) {
	originalClient := afCallbackHTTPClient
	t.Cleanup(func() { afCallbackHTTPClient = originalClient })

	var afReceivedBody []byte
	afCallbackHTTPClient = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		// TS 29.500 §6.7.3: notifications are sent without an OAuth2 access token.
		require.Empty(t, req.Header.Get("Authorization"))
		var readErr error
		afReceivedBody, readErr = io.ReadAll(req.Body)
		require.NoError(t, readErr)
		return &http.Response{
			StatusCode: http.StatusNoContent,
			Body:       io.NopCloser(strings.NewReader("")),
			Header:     make(http.Header),
		}, nil
	})}

	nefCtx := nefApp.Context()
	af := nefCtx.NewAf("af-amf-callback-test-2")
	af.Mu.Lock()
	correID := nefCtx.NewCorreID()
	monSub := &models.Nef_MonEvt_MonitoringEventSubscription{
		Msisdn:                  "0900000001",
		NotificationDestination: "http://af.example.com/notify",
		MonitoringType:          models.Nef_MonEvt_MonitoringType_UE_REACHABILITY,
		Self:                    "http://nef.example.com/3gpp-monitoring-event/v1/af-amf-callback-test-2/subscriptions/1",
	}
	monSubCtx := af.NewMonSub(correID, monSub)
	af.MonSubs[monSubCtx.SubID] = monSubCtx
	nefCtx.AddAf(af)
	af.Mu.Unlock()
	defer func() {
		nefCtx.DeleteAf(af.AfID)
		nefCtx.ResetCorreID()
	}()

	eventTime := time.Now().UTC()
	notif := &models.Amf_EvtExpos_AmfEventNotification{
		NotifyCorrelationId: monSubCtx.NotifCorreID,
		ReportList: []models.Amf_EvtExpos_AmfEventReport{
			{
				Type:      models.Amf_EvtExpos_AmfEventType_REACHABILITY_REPORT,
				TimeStamp: &eventTime,
			},
		},
	}

	c, w := newGinContext(t)
	nefApp.Processor().AmfEventNotification(c, notif)
	c.Writer.WriteHeaderNow()

	require.Equal(t, http.StatusNoContent, w.Code)
	require.NotEmpty(t, afReceivedBody, "AF mock should have received the notification body")

	var forwarded models.Nef_MonEvt_MonitoringNotification
	require.NoError(t, json.Unmarshal(afReceivedBody, &forwarded))
	require.Equal(t, monSub.Self, forwarded.Subscription)
	require.Len(t, forwarded.MonitoringEventReports, 1)
	require.Equal(t, monSub.Msisdn, forwarded.MonitoringEventReports[0].Msisdn)
	require.Equal(t, monSub.MonitoringType, forwarded.MonitoringEventReports[0].MonitoringType)
}

// TestMonitoringEventNotificationE2E verifies the full notification path without
// seeding state directly: subscribe via PostMonitoringEventSubscription, then
// fire an AMF event notification and assert the AF receives the translated body.
func TestMonitoringEventNotificationE2E(t *testing.T) {
	openapi.InterceptInnerHttp2Client(t, false)
	originalClient := afCallbackHTTPClient
	t.Cleanup(func() { afCallbackHTTPClient = originalClient })

	var afReceivedBody []byte
	afCallbackHTTPClient = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		var err error
		afReceivedBody, err = io.ReadAll(req.Body)
		require.NoError(t, err)
		return &http.Response{
			StatusCode: http.StatusNoContent,
			Body:       io.NopCloser(strings.NewReader("")),
			Header:     make(http.Header),
		}, nil
	})}

	initNRFDiscUDMSdmStub()
	initUDMSdmGetSupiOrGpsiStub(http.StatusOK, "imsi-208930000000001")
	initNRFDiscAMFStub()
	initAMFEvtsCreateSubscriptionStub(http.StatusCreated, "amf-sub-e2e")

	sub := models.Nef_MonEvt_MonitoringEventSubscription{
		ExternalId:              "10001@domain.com",
		NotificationDestination: "http://127.0.0.100:8000/notify",
		MonitoringType:          models.Nef_MonEvt_MonitoringType_UE_REACHABILITY,
		MaximumNumberOfReports:  1,
	}

	ginCtx, rec := newGinContext(t)
	nefApp.Processor().PostMonitoringEventSubscription(ginCtx, "af-e2e", &sub)
	ginCtx.Writer.WriteHeaderNow()
	require.Equal(t, http.StatusCreated, rec.Code)

	nefCtx := nefApp.Context()
	t.Cleanup(func() {
		nefCtx.DeleteAf("af-e2e")
		nefCtx.ResetCorreID()
	})

	af := nefCtx.GetAf("af-e2e")
	require.NotNil(t, af)
	af.Mu.RLock()
	var correID string
	for _, monSubCtx := range af.MonSubs {
		correID = monSubCtx.NotifCorreID
		break
	}
	af.Mu.RUnlock()
	require.NotEmpty(t, correID, "subscription must have a correlation ID after create")

	eventTime := time.Now().UTC()
	notif := &models.Amf_EvtExpos_AmfEventNotification{
		NotifyCorrelationId: correID,
		ReportList: []models.Amf_EvtExpos_AmfEventReport{
			{
				Type:      models.Amf_EvtExpos_AmfEventType_REACHABILITY_REPORT,
				TimeStamp: &eventTime,
			},
		},
	}

	ginCtx2, rec2 := newGinContext(t)
	nefApp.Processor().AmfEventNotification(ginCtx2, notif)
	ginCtx2.Writer.WriteHeaderNow()
	require.Equal(t, http.StatusNoContent, rec2.Code)

	require.NotEmpty(t, afReceivedBody, "AF must receive the forwarded notification")
	var forwarded models.Nef_MonEvt_MonitoringNotification
	require.NoError(t, json.Unmarshal(afReceivedBody, &forwarded))
	require.Len(t, forwarded.MonitoringEventReports, 1)
	require.Equal(t, models.Nef_MonEvt_MonitoringType_UE_REACHABILITY, forwarded.MonitoringEventReports[0].MonitoringType)
}

// TestAmfEventNotification_AfReturnsError verifies that AmfEventNotification returns
// 502 (BadGateway) when the AF callback endpoint responds with a non-2xx status.
func TestAmfEventNotification_AfReturnsError(t *testing.T) {
	originalClient := afCallbackHTTPClient
	t.Cleanup(func() { afCallbackHTTPClient = originalClient })

	afCallbackHTTPClient = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusForbidden,
			Body:       io.NopCloser(strings.NewReader(`{"status":403,"title":"Forbidden"}`)),
			Header:     make(http.Header),
		}, nil
	})}

	nefCtx := nefApp.Context()
	af := nefCtx.NewAf("af-amf-callback-test-3")
	af.Mu.Lock()
	correID := nefCtx.NewCorreID()
	monSub := &models.Nef_MonEvt_MonitoringEventSubscription{
		NotificationDestination: "http://af.example.com/notify",
		MonitoringType:          models.Nef_MonEvt_MonitoringType_UE_REACHABILITY,
	}
	monSubCtx := af.NewMonSub(correID, monSub)
	af.MonSubs[monSubCtx.SubID] = monSubCtx
	nefCtx.AddAf(af)
	af.Mu.Unlock()
	defer func() {
		nefCtx.DeleteAf(af.AfID)
		nefCtx.ResetCorreID()
	}()

	c, w := newGinContext(t)
	notif := &models.Amf_EvtExpos_AmfEventNotification{NotifyCorrelationId: monSubCtx.NotifCorreID}
	nefApp.Processor().AmfEventNotification(c, notif)
	c.Writer.WriteHeaderNow()

	require.Equal(t, http.StatusBadGateway, w.Code)
}

// TestAmfEventNotification_MaxReportsEnforced verifies that the report limit spans batches
// and the final batch is truncated before forwarding.
func TestAmfEventNotification_MaxReportsEnforced(t *testing.T) {
	openapi.InterceptInnerHttp2Client(t, false)
	initNRFDiscAMFStub()
	initAMFEvtsDeleteSubscriptionStub(http.StatusNoContent)

	originalClient := afCallbackHTTPClient
	t.Cleanup(func() { afCallbackHTTPClient = originalClient })

	var forwarded []models.Nef_MonEvt_MonitoringNotification
	afCallbackHTTPClient = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		var body models.Nef_MonEvt_MonitoringNotification
		require.NoError(t, json.NewDecoder(req.Body).Decode(&body))
		forwarded = append(forwarded, body)
		return &http.Response{
			StatusCode: http.StatusNoContent,
			Body:       io.NopCloser(strings.NewReader("")),
			Header:     make(http.Header),
		}, nil
	})}

	nefCtx := nefApp.Context()
	af := nefCtx.NewAf("af-maxreports-test")
	af.Mu.Lock()
	correID := nefCtx.NewCorreID()
	monSub := &models.Nef_MonEvt_MonitoringEventSubscription{
		NotificationDestination: "http://af.example.com/notify",
		MonitoringType:          models.Nef_MonEvt_MonitoringType_UE_REACHABILITY,
		MaximumNumberOfReports:  3,
	}
	monSubCtx := af.NewMonSub(correID, monSub)
	monSubCtx.AmfSubID = "amf-sub-maxreports"
	af.MonSubs[monSubCtx.SubID] = monSubCtx
	nefCtx.AddAf(af)
	af.Mu.Unlock()
	t.Cleanup(func() {
		nefCtx.DeleteAf(af.AfID)
		nefCtx.ResetCorreID()
	})

	notif := &models.Amf_EvtExpos_AmfEventNotification{
		NotifyCorrelationId: monSubCtx.NotifCorreID,
		ReportList: []models.Amf_EvtExpos_AmfEventReport{
			{Type: models.Amf_EvtExpos_AmfEventType_REACHABILITY_REPORT},
			{Type: models.Amf_EvtExpos_AmfEventType_REACHABILITY_REPORT},
		},
	}

	c1, w1 := newGinContext(t)
	nefApp.Processor().AmfEventNotification(c1, notif)
	c1.Writer.WriteHeaderNow()
	require.Equal(t, http.StatusNoContent, w1.Code)

	c2, w2 := newGinContext(t)
	nefApp.Processor().AmfEventNotification(c2, notif)
	c2.Writer.WriteHeaderNow()
	require.Equal(t, http.StatusNoContent, w2.Code)

	c3, w3 := newGinContext(t)
	nefApp.Processor().AmfEventNotification(c3, notif)
	c3.Writer.WriteHeaderNow()
	require.Equal(t, http.StatusNotFound, w3.Code)

	require.Len(t, forwarded, 2)
	require.Len(t, forwarded[0].MonitoringEventReports, 2)
	require.Len(t, forwarded[1].MonitoringEventReports, 1)
}

// TestAmfEventNotification_ExpiredSubscription verifies that a notification arriving after
// MonitorExpireTime is silently dropped (204), the subscription is removed, and the AMF
// subscription is deleted.
func TestAmfEventNotification_ExpiredSubscription(t *testing.T) {
	openapi.InterceptInnerHttp2Client(t, false)
	initNRFDiscAMFStub()
	initAMFEvtsDeleteSubscriptionStub(http.StatusNoContent)

	originalClient := afCallbackHTTPClient
	t.Cleanup(func() { afCallbackHTTPClient = originalClient })

	afCalled := false
	afCallbackHTTPClient = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		afCalled = true
		return &http.Response{
			StatusCode: http.StatusNoContent,
			Body:       io.NopCloser(strings.NewReader("")),
			Header:     make(http.Header),
		}, nil
	})}

	nefCtx := nefApp.Context()
	af := nefCtx.NewAf("af-expiry-test")
	af.Mu.Lock()
	correID := nefCtx.NewCorreID()
	pastTime := time.Now().UTC().Add(-time.Minute)
	monSub := &models.Nef_MonEvt_MonitoringEventSubscription{
		NotificationDestination: "http://af.example.com/notify",
		MonitoringType:          models.Nef_MonEvt_MonitoringType_UE_REACHABILITY,
		MonitorExpireTime:       &pastTime,
	}
	monSubCtx := af.NewMonSub(correID, monSub)
	monSubCtx.AmfSubID = "amf-sub-expiry"
	af.MonSubs[monSubCtx.SubID] = monSubCtx
	nefCtx.AddAf(af)
	af.Mu.Unlock()
	t.Cleanup(func() {
		nefCtx.DeleteAf(af.AfID)
		nefCtx.ResetCorreID()
	})

	c, w := newGinContext(t)
	nefApp.Processor().AmfEventNotification(c, &models.Amf_EvtExpos_AmfEventNotification{
		NotifyCorrelationId: monSubCtx.NotifCorreID,
	})
	c.Writer.WriteHeaderNow()

	require.Equal(t, http.StatusNoContent, w.Code)
	require.False(t, afCalled, "AF must not be called for an expired subscription")

	af.Mu.RLock()
	_, stillExists := af.MonSubs[monSubCtx.SubID]
	af.Mu.RUnlock()
	require.False(t, stillExists, "expired subscription must be removed from the map")
}

func TestSBICallbackTLSVerification(t *testing.T) {
	previous := afCallbackHTTPClient
	t.Cleanup(func() { afCallbackHTTPClient = previous })
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	defer server.Close()
	for _, verify := range []bool{false, true} {
		configureAFCallbackHTTPClient(verify)
		err := postNotificationToAf(
			server.URL, &models.Smf_EvtExpos_NsmfEventExposureNotification{}, context.Background(),
		)
		if verify {
			var unknown x509.UnknownAuthorityError
			if !errors.As(err, &unknown) {
				t.Fatalf("expected certificate rejection, got %v", err)
			}
		} else if err != nil {
			t.Fatal(err)
		}
	}
}

func TestSmfNotificationRejectsUnsupportedAcknowledgement(t *testing.T) {
	originalClient := afCallbackHTTPClient
	t.Cleanup(func() { afCallbackHTTPClient = originalClient })
	afCallbackHTTPClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("unexpected callback to AF")
		return nil, nil
	})}

	nefCtx := nefApp.Context()
	af := nefCtx.NewAf("af-ack-test")
	af.Mu.Lock()
	sub := af.NewSub(nefCtx.NewCorreID(), &models.Nef_TrafInfl_TrafficInfluSub{
		NotificationDestination: "http://af.example.test/notify",
	})
	af.Subs[sub.SubID] = sub
	nefCtx.AddAf(af)
	af.Mu.Unlock()
	t.Cleanup(func() {
		nefCtx.DeleteAf(af.AfID)
		nefCtx.ResetCorreID()
	})

	c, w := newGinContext(t)
	const ackURI = "http://smf.example.test/internal/ack"
	nefApp.Processor().SmfNotification(c, &models.Smf_EvtExpos_NsmfEventExposureNotification{
		NotifId: sub.NotifCorreID,
		AckUri:  ackURI,
	})
	require.Equal(t, http.StatusNotImplemented, w.Code)
	require.NotContains(t, w.Body.String(), ackURI)
}
