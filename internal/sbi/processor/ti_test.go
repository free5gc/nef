package processor

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path"
	"sync"
	"testing"
	"time"

	nef_context "github.com/free5gc/nef/internal/context"
	"github.com/free5gc/openapi"
	"github.com/free5gc/openapi/models"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/h2non/gock"
	"github.com/stretchr/testify/require"
)

var (
	tiSub1ForAf1 = models.Nef_TrafInfl_TrafficInfluSub{
		AfServiceId:             "Service1",
		AfAppId:                 "App1",
		NotificationDestination: "http://127.0.0.100:8000/nnef-callback/v1/traffic-influence/app1",
		Dnn:                     "internet",
		Snssai: &models.Snssai{
			Sst: 1,
			Sd:  "010203",
		},
		AnyUeInd: true,
		TrafficFilters: []models.Nef_FlowInfo{
			{
				FlowId: 1,
				FlowDescriptions: []string{
					"permit out ip from 192.168.0.21 to 10.60.0.0/16",
				},
			},
		},
		TrafficRoutes: []models.RouteToLocation{
			{
				Dnai: "mec",
				RouteInfo: &models.RouteInformation{
					Ipv4Addr:   "10.60.0.1",
					PortNumber: 0,
				},
			},
		},
	}

	tiSub2ForAf1 = models.Nef_TrafInfl_TrafficInfluSub{
		AfServiceId:             "Service2",
		AfAppId:                 "App2",
		NotificationDestination: "http://127.0.0.100:8000/nnef-callback/v1/traffic-influence/app2",
		Dnn:                     "internet",
		Snssai: &models.Snssai{
			Sst: 1,
			Sd:  "010203",
		},
		AnyUeInd: true,
		TrafficFilters: []models.Nef_FlowInfo{
			{
				FlowId: 1,
				FlowDescriptions: []string{
					"permit out ip from 192.168.0.22 to 10.60.0.0/16",
				},
			},
		},
		TrafficRoutes: []models.RouteToLocation{
			{
				Dnai: "mec",
				RouteInfo: &models.RouteInformation{
					Ipv4Addr:   "10.60.0.1",
					PortNumber: 0,
				},
			},
		},
	}

	tiSub3ForAf1 = models.Nef_TrafInfl_TrafficInfluSub{
		AfServiceId:             "Service3",
		AfAppId:                 "App3",
		NotificationDestination: "http://127.0.0.100:8000/nnef-callback/v1/traffic-influence/app3",
		Dnn:                     "internet",
		Snssai: &models.Snssai{
			Sst: 1,
			Sd:  "010203",
		},
		Ipv4Addr: "10.60.0.10",
		TrafficFilters: []models.Nef_FlowInfo{
			{
				FlowId: 1,
				FlowDescriptions: []string{
					"permit out ip from 192.168.0.23 to 10.60.0.10",
				},
			},
		},
		TrafficRoutes: []models.RouteToLocation{
			{
				Dnai: "mec",
				RouteInfo: &models.RouteInformation{
					Ipv4Addr:   "10.60.0.1",
					PortNumber: 0,
				},
			},
		},
	}

	tiSub4ForAf1 = models.Nef_TrafInfl_TrafficInfluSub{
		AfServiceId:             "Service4",
		NotificationDestination: "http://127.0.0.100:8000/nnef-callback/v1/traffic-influence/app4",
		Dnn:                     "internet",
		Snssai: &models.Snssai{
			Sst: 1,
			Sd:  "010203",
		},
		Ipv4Addr: "10.60.0.10",
	}

	tiSub5ForAf1 = models.Nef_TrafInfl_TrafficInfluSub{
		AfServiceId:             "Service5",
		AfAppId:                 "App5",
		NotificationDestination: "http://127.0.0.100:8000/nnef-callback/v1/traffic-influence/app5",
		TrafficFilters: []models.Nef_FlowInfo{
			{
				FlowId: 1,
				FlowDescriptions: []string{
					"permit out ip from 192.168.0.23 to 10.60.0.10",
				},
			},
		},
		TrafficRoutes: []models.RouteToLocation{
			{
				Dnai: "mec",
				RouteInfo: &models.RouteInformation{
					Ipv4Addr:   "10.60.0.1",
					PortNumber: 0,
				},
			},
		},
	}

	tiSub6ForAf1 = models.Nef_TrafInfl_TrafficInfluSub{
		AfServiceId:             "Service6",
		AfAppId:                 "App6",
		AnyUeInd:                true,
		Dnn:                     "internet",
		NotificationDestination: "http://127.0.0.100:8000/nnef-callback/v1/traffic-influence/app6",
		Snssai: &models.Snssai{
			Sst: 1,
			Sd:  "010203",
		},
		Ipv4Addr: "10.60.0.11",
		TrafficFilters: []models.Nef_FlowInfo{
			{
				FlowId: 1,
				FlowDescriptions: []string{
					"permit out ip from 192.168.0.26 to 10.60.0.0/16",
					"permit out ip from 192.168.0.24 to 10.60.0.11",
				},
			},
		},
	}
	tiSub8ForAf1 = models.Nef_TrafInfl_TrafficInfluSub{
		AfServiceId: "Service8",
		AfAppId:     "App8",
		Dnn:         "internet",
		Snssai: &models.Snssai{
			Sst: 1,
			Sd:  "010203",
		},
		AnyUeInd: true,
		TrafficFilters: []models.Nef_FlowInfo{
			{
				FlowId: 1,
				FlowDescriptions: []string{
					"permit out ip from 192.168.0.21 to 10.60.0.0/16",
				},
			},
		},
		TrafficRoutes: []models.RouteToLocation{
			{
				Dnai: "mec",
			},
		},
	}

	tiSubPatch1ForAf1 = models.Nef_TrafInfl_TrafficInfluSubPatch{
		TrafficFilters: []models.Nef_FlowInfo{
			{
				FlowId: 1,
				FlowDescriptions: []string{
					"permit out ip from 192.168.0.25 to 10.60.0.10",
				},
			},
		},
		TrafficRoutes: []models.RouteToLocation{
			{
				Dnai: "mec5",
			},
		},
	}
)

func TestGetTrafficInfluenceSubscription(t *testing.T) {
	openapi.InterceptInnerHttp2Client(t, false)
	testCases := []struct {
		description      string
		afID             string
		expectedResponse *HandlerResponse
	}{
		{
			description: "TC1: AfID found, should return all TrafficInfluSub",
			afID:        "af1",
			expectedResponse: &HandlerResponse{
				Status: http.StatusOK,
				Body:   &[]models.Nef_TrafInfl_TrafficInfluSub{tiSub1ForAf1, tiSub2ForAf1},
			},
		},
		{
			description: "TC2: AfID not found, should return ProblemDetails",
			afID:        "af3",
			expectedResponse: &HandlerResponse{
				Status: http.StatusNotFound,
				Body: &models.ProblemDetails{
					Status: http.StatusNotFound,
					Title:  "Data not found",
					Detail: "AF is not found",
				},
			},
		},
	}

	nefCtx := nefApp.Context()
	af1 := nefCtx.NewAf("af1")
	af1.Mu.Lock()
	correID1 := nefCtx.NewCorreID()
	afSub1 := af1.NewSub(correID1, &tiSub1ForAf1)
	af1.Subs[afSub1.SubID] = afSub1

	correID2 := nefCtx.NewCorreID()
	afSub2 := af1.NewSub(correID2, &tiSub2ForAf1)
	af1.Subs[afSub2.SubID] = afSub2
	nefCtx.AddAf(af1)
	af1.Mu.Unlock()

	for _, tc := range testCases {
		t.Run(tc.description, func(t *testing.T) {
			httpRecorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(httpRecorder)

			nefApp.Processor().GetTrafficInfluenceSubscription(c, tc.afID)
			require.Equal(t, tc.expectedResponse.Status, httpRecorder.Code)

			if trafficInfluSub, ok := tc.expectedResponse.Body.(*[]models.Nef_TrafInfl_TrafficInfluSub); ok {
				var rspSubs []models.Nef_TrafInfl_TrafficInfluSub
				require.NoError(t, json.Unmarshal(httpRecorder.Body.Bytes(), &rspSubs))
				require.ElementsMatch(t, *trafficInfluSub, rspSubs)
			} else {
				assertJSONBodyEqual(t, tc.expectedResponse.Body, httpRecorder.Body.Bytes())
			}
		})
	}

	nefCtx.DeleteAf(af1.AfID)
	nefCtx.ResetCorreID()
}

func TestGetGetIndividualTrafficInfluenceSubscription(t *testing.T) {
	openapi.InterceptInnerHttp2Client(t, false)
	testCases := []struct {
		description      string
		afID             string
		subID            string
		expectedResponse *HandlerResponse
	}{
		{
			description: "TC1: AfID & SubID found, should return the PfdDataforApp",
			afID:        "af1",
			subID:       "1",
			expectedResponse: &HandlerResponse{
				Status: http.StatusOK,
				Body:   &tiSub1ForAf1,
			},
		},
		{
			description: "TC2: AfID found but SubID not found , should return the ProblemDetails",
			afID:        "af1",
			subID:       "2",
			expectedResponse: &HandlerResponse{
				Status: http.StatusNotFound,
				Body: &models.ProblemDetails{
					Status: http.StatusNotFound,
					Title:  "Data not found",
					Detail: "Subscription is not found",
				},
			},
		},
		{
			description: "TC3: AF ID not found, should return ProblemDetails",
			afID:        "af3",
			subID:       "3",
			expectedResponse: &HandlerResponse{
				Status: http.StatusNotFound,
				Body: &models.ProblemDetails{
					Status: http.StatusNotFound,
					Title:  "Data not found",
					Detail: "AF is not found",
				},
			},
		},
	}

	nefCtx := nefApp.Context()
	af1 := nefCtx.NewAf("af1")
	af1.Mu.Lock()
	correID1 := nefCtx.NewCorreID()
	afSub1 := af1.NewSub(correID1, &tiSub1ForAf1)
	af1.Subs[afSub1.SubID] = afSub1
	nefCtx.AddAf(af1)
	af1.Mu.Unlock()

	for _, tc := range testCases {
		t.Run(tc.description, func(t *testing.T) {
			httpRecorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(httpRecorder)

			nefApp.Processor().GetIndividualTrafficInfluenceSubscription(c, tc.afID, tc.subID)
			require.Equal(t, tc.expectedResponse.Status, httpRecorder.Code)

			assertJSONBodyEqual(t, tc.expectedResponse.Body, httpRecorder.Body.Bytes())
		})
	}

	nefCtx.DeleteAf(af1.AfID)
	nefCtx.ResetCorreID()
}

func TestPostTrafficInfluenceSubscription(t *testing.T) {
	openapi.InterceptInnerHttp2Client(t, false)
	initNRFDiscPCFStub()
	initUDRDrPutTiDataStub(http.StatusNoContent)
	initPCFPaPostAppSessionsStub(http.StatusCreated)
	defer gock.Off()

	rspTiSub1 := tiSub1ForAf1
	rspTiSub1.Self = nefApp.Processor().genTrafficInfluSubURI("af1", "1")

	rspTiSub2 := tiSub3ForAf1
	rspTiSub2.Self = nefApp.Processor().genTrafficInfluSubURI("af1", "2")

	testCases := []struct {
		description      string
		afID             string
		tiSub            *models.Nef_TrafInfl_TrafficInfluSub
		expectedResponse *HandlerResponse
	}{
		{
			description: "TC1: Successful AnyUE subscription, should put tiData to UDR",
			afID:        "af1",
			tiSub:       &tiSub1ForAf1,
			expectedResponse: &HandlerResponse{
				Status: http.StatusCreated,
				Headers: map[string][]string{
					"Location": {rspTiSub1.Self},
				},
				Body: &rspTiSub1,
			},
		},
		{
			description: "TC2: Successful UEIPv4 subscription, should post AppSession to PCF",
			afID:        "af1",
			tiSub:       &tiSub3ForAf1,
			expectedResponse: &HandlerResponse{
				Status: http.StatusCreated,
				Headers: map[string][]string{
					"Location": {rspTiSub2.Self},
				},
				Body: &rspTiSub2,
			},
		},
		{
			description: "TC3: Missing notificationDestination",
			afID:        "af1",
			tiSub:       &tiSub8ForAf1,
			expectedResponse: &HandlerResponse{
				Status: http.StatusBadRequest,
				Body: &models.ProblemDetails{
					Status: http.StatusBadRequest,
					Title:  "Malformed request syntax",
					Detail: "Missing notificationDestination",
				},
			},
		},
		{
			description: "TC4: Missing one of afAppId, trafficFilters or ethTrafficFilters",
			afID:        "af1",
			tiSub:       &tiSub4ForAf1,
			expectedResponse: &HandlerResponse{
				Status: http.StatusBadRequest,
				Body: &models.ProblemDetails{
					Status: http.StatusBadRequest,
					Title:  "Malformed request syntax",
					Detail: "Missing one of afAppId, trafficFilters or ethTrafficFilters",
				},
			},
		},
		{
			description: "TC5: Missing one of Gpsi, Ipv4Addr, Ipv6Addr, ExternalGroupId, AnyUeInd",
			afID:        "af1",
			tiSub:       &tiSub5ForAf1,
			expectedResponse: &HandlerResponse{
				Status: http.StatusBadRequest,
				Body: &models.ProblemDetails{
					Status: http.StatusBadRequest,
					Title:  "Malformed request syntax",
					Detail: "Missing one of Gpsi, Ipv4Addr, Ipv6Addr, ExternalGroupId, AnyUeInd",
				},
			},
		},
		{
			description: "TC5: Missing trafficRoutes",
			afID:        "af1",
			tiSub:       &tiSub6ForAf1,
			expectedResponse: &HandlerResponse{
				Status: http.StatusBadRequest,
				Body: &models.ProblemDetails{
					Status: http.StatusBadRequest,
					Title:  "Malformed request syntax",
					Detail: "Missing trafficRoutes",
				},
			},
		},
	}

	nefCtx := nefApp.Context()
	for _, tc := range testCases {
		t.Run(tc.description, func(t *testing.T) {
			httpRecorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(httpRecorder)

			nefApp.Processor().PostTrafficInfluenceSubscription(c, tc.afID, tc.tiSub)
			require.Equal(t, tc.expectedResponse.Status, httpRecorder.Code)

			if tc.expectedResponse.Headers != nil {
				for k, v := range tc.expectedResponse.Headers {
					resp := httpRecorder.Result()
					defer func() {
						if err := resp.Body.Close(); err != nil {
							t.Errorf("failed to close resp body: %v", err)
						}
					}()

					require.ElementsMatch(t, v, resp.Header.Values(k))
				}
			}

			assertJSONBodyEqual(t, tc.expectedResponse.Body, httpRecorder.Body.Bytes())
		})
	}
	nefCtx.DeleteAf("af1")
	nefCtx.ResetCorreID()
}

func TestDeleteIndividualTrafficInfluenceSubscription(t *testing.T) {
	openapi.InterceptInnerHttp2Client(t, false)
	initNRFDiscPCFStub()
	initUDRDrDeleteTiDataStub(http.StatusNoContent)
	initPCFPaDeleteAppSessionsStub(http.StatusNoContent)
	defer gock.Off()

	testCases := []struct {
		description      string
		afID             string
		subID            string
		expectedResponse *HandlerResponse
	}{
		{
			description: "TC1: Successful delete TI subscription to UDR",
			afID:        "af1",
			subID:       "1",
			expectedResponse: &HandlerResponse{
				Status: http.StatusNoContent,
			},
		},
		{
			description: "TC2: Successful delete TI subscription to PCF",
			afID:        "af1",
			subID:       "2",
			expectedResponse: &HandlerResponse{
				Status: http.StatusNoContent,
			},
		},
		{
			description: "TC3: Delete non-existed TI subscription",
			afID:        "af1",
			subID:       "3",
			expectedResponse: &HandlerResponse{
				Status: http.StatusNotFound,
				Body: &models.ProblemDetails{
					Status: http.StatusNotFound,
					Title:  "Data not found",
					Detail: "Subscription is not found",
				},
			},
		},
	}

	nefCtx := nefApp.Context()
	af1 := nefCtx.NewAf("af1")
	af1.Mu.Lock()
	correID1 := nefCtx.NewCorreID()
	afSub1 := af1.NewSub(correID1, &tiSub1ForAf1)
	afSub1.InfluID = uuid.New().String()
	af1.Subs[afSub1.SubID] = afSub1

	correID2 := nefCtx.NewCorreID()
	afSub2 := af1.NewSub(correID2, &tiSub3ForAf1)
	af1.Subs[afSub2.SubID] = afSub2
	afSub2.PcfPaUri, afSub2.AppSessID = "http://127.0.0.7:8000", "12345"
	nefCtx.AddAf(af1)
	af1.Mu.Unlock()

	for _, tc := range testCases {
		t.Run(tc.description, func(t *testing.T) {
			httpRecorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(httpRecorder)

			nefApp.Processor().DeleteIndividualTrafficInfluenceSubscription(c, tc.afID, tc.subID)
			c.Writer.WriteHeaderNow()
			require.Equal(t, tc.expectedResponse.Status, httpRecorder.Code)

			assertJSONBodyEqual(t, tc.expectedResponse.Body, httpRecorder.Body.Bytes())
		})
	}
	nefCtx.DeleteAf(af1.AfID)
	nefCtx.ResetCorreID()
}

func TestPatchIndividualTrafficInfluenceSubscription(t *testing.T) {
	openapi.InterceptInnerHttp2Client(t, false)
	initNRFDiscPCFStub()
	initUDRDrPatchTiDataStub(http.StatusNoContent)
	initPCFPaPatchAppSessionsStub(http.StatusNoContent)
	defer gock.Off()

	rspTiSub1 := tiSub1ForAf1
	rspTiSub1.TrafficFilters = tiSubPatch1ForAf1.TrafficFilters
	rspTiSub1.TrafficRoutes = tiSubPatch1ForAf1.TrafficRoutes

	rspTiSub2 := tiSub3ForAf1
	rspTiSub2.TrafficFilters = tiSubPatch1ForAf1.TrafficFilters
	rspTiSub2.TrafficRoutes = tiSubPatch1ForAf1.TrafficRoutes

	testCases := []struct {
		description      string
		afID             string
		subID            string
		tiSubPatch       *models.Nef_TrafInfl_TrafficInfluSubPatch
		expectedResponse *HandlerResponse
	}{
		{
			description: "TC1: Successful patch TI subscription to UDR",
			afID:        "af1",
			subID:       "1",
			tiSubPatch:  &tiSubPatch1ForAf1,
			expectedResponse: &HandlerResponse{
				Status: http.StatusOK,
				Body:   &rspTiSub1,
			},
		},
		{
			description: "TC2: Successful patch TI subscription to PCF",
			afID:        "af1",
			subID:       "2",
			tiSubPatch:  &tiSubPatch1ForAf1,
			expectedResponse: &HandlerResponse{
				Status: http.StatusOK,
				Body:   &rspTiSub2,
			},
		},
		{
			description: "TC3: Patch non-existed TI subscription",
			afID:        "af1",
			subID:       "3",
			tiSubPatch:  &tiSubPatch1ForAf1,
			expectedResponse: &HandlerResponse{
				Status: http.StatusNotFound,
				Body: &models.ProblemDetails{
					Status: http.StatusNotFound,
					Title:  "Data not found",
					Detail: "Subscription is not found",
				},
			},
		},
	}

	nefCtx := nefApp.Context()
	af1 := nefCtx.NewAf("af1")
	af1.Mu.Lock()
	correID1 := nefCtx.NewCorreID()
	afSub1 := af1.NewSub(correID1, &tiSub1ForAf1)
	afSub1.InfluID = uuid.New().String()
	af1.Subs[afSub1.SubID] = afSub1

	correID2 := nefCtx.NewCorreID()
	afSub2 := af1.NewSub(correID2, &tiSub3ForAf1)
	af1.Subs[afSub2.SubID] = afSub2
	afSub2.PcfPaUri, afSub2.AppSessID = "http://127.0.0.7:8000", "12345"
	nefCtx.AddAf(af1)
	af1.Mu.Unlock()

	for _, tc := range testCases {
		t.Run(tc.description, func(t *testing.T) {
			httpRecorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(httpRecorder)

			nefApp.Processor().PatchIndividualTrafficInfluenceSubscription(
				c, tc.afID, tc.subID, tc.tiSubPatch)
			require.Equal(t, tc.expectedResponse.Status, httpRecorder.Code)

			assertJSONBodyEqual(t, tc.expectedResponse.Body, httpRecorder.Body.Bytes())
		})
	}
	nefCtx.DeleteAf(af1.AfID)
	nefCtx.ResetCorreID()
}

func TestPutIndividualTrafficInfluenceSubscription(t *testing.T) {
	openapi.InterceptInnerHttp2Client(t, false)
	initNRFDiscPCFStub()
	initUDRDrPutTiDataStub(http.StatusNoContent)
	initPCFPaPostAppSessionsStub(http.StatusCreated)
	defer gock.Off()

	testCases := []struct {
		description      string
		afID             string
		subID            string
		tiSub            *models.Nef_TrafInfl_TrafficInfluSub
		expectedResponse *HandlerResponse
	}{
		{
			description: "TC1: Successful put TI subscription to UDR",
			afID:        "af1",
			subID:       "1",
			tiSub:       &tiSub2ForAf1,
			expectedResponse: &HandlerResponse{
				Status: http.StatusOK,
				Body:   &tiSub2ForAf1,
			},
		},
		{
			description: "TC2: Successful put TI subscription to PCF",
			afID:        "af1",
			subID:       "2",
			tiSub:       &tiSub2ForAf1,
			expectedResponse: &HandlerResponse{
				Status: http.StatusOK,
				Body:   &tiSub2ForAf1,
			},
		},
		{
			description: "TC3: Put non-existed TI subscription",
			afID:        "af1",
			subID:       "3",
			tiSub:       &tiSub2ForAf1,
			expectedResponse: &HandlerResponse{
				Status: http.StatusNotFound,
				Body: &models.ProblemDetails{
					Status: http.StatusNotFound,
					Title:  "Data not found",
					Detail: "Subscription is not found",
				},
			},
		},
		{
			description: "TC4: Missing notificationDestination",
			afID:        "af1",
			subID:       "1",
			tiSub:       &tiSub8ForAf1,
			expectedResponse: &HandlerResponse{
				Status: http.StatusBadRequest,
				Body: &models.ProblemDetails{
					Status: http.StatusBadRequest,
					Title:  "Malformed request syntax",
					Detail: "Missing notificationDestination",
				},
			},
		},
		{
			description: "TC5: Missing one of afAppId, trafficFilters or ethTrafficFilters",
			afID:        "af1",
			subID:       "4",
			tiSub:       &tiSub4ForAf1,
			expectedResponse: &HandlerResponse{
				Status: http.StatusBadRequest,
				Body: &models.ProblemDetails{
					Status: http.StatusBadRequest,
					Title:  "Malformed request syntax",
					Detail: "Missing one of afAppId, trafficFilters or ethTrafficFilters",
				},
			},
		},
		{
			description: "TC6: Missing one of Gpsi, Ipv4Addr, Ipv6Addr, ExternalGroupId, AnyUeInd",
			afID:        "af1",
			subID:       "5",
			tiSub:       &tiSub5ForAf1,
			expectedResponse: &HandlerResponse{
				Status: http.StatusBadRequest,
				Body: &models.ProblemDetails{
					Status: http.StatusBadRequest,
					Title:  "Malformed request syntax",
					Detail: "Missing one of Gpsi, Ipv4Addr, Ipv6Addr, ExternalGroupId, AnyUeInd",
				},
			},
		},
		{
			description: "TC6: Missing trafficRoutes",
			afID:        "af1",
			subID:       "6",
			tiSub:       &tiSub6ForAf1,
			expectedResponse: &HandlerResponse{
				Status: http.StatusBadRequest,
				Body: &models.ProblemDetails{
					Status: http.StatusBadRequest,
					Title:  "Malformed request syntax",
					Detail: "Missing trafficRoutes",
				},
			},
		},
	}

	nefCtx := nefApp.Context()
	af1 := nefCtx.NewAf("af1")
	af1.Mu.Lock()
	correID1 := nefCtx.NewCorreID()
	afSub1 := af1.NewSub(correID1, &tiSub1ForAf1)
	afSub1.InfluID = uuid.New().String()
	af1.Subs[afSub1.SubID] = afSub1

	correID2 := nefCtx.NewCorreID()
	afSub2 := af1.NewSub(correID2, &tiSub3ForAf1)
	af1.Subs[afSub2.SubID] = afSub2
	afSub2.PcfPaUri, afSub2.AppSessID = "http://127.0.0.7:8000", "12345"
	nefCtx.AddAf(af1)
	af1.Mu.Unlock()

	for _, tc := range testCases {
		t.Run(tc.description, func(t *testing.T) {
			httpRecorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(httpRecorder)

			nefApp.Processor().PutIndividualTrafficInfluenceSubscription(
				c, tc.afID, tc.subID, tc.tiSub)
			require.Equal(t, tc.expectedResponse.Status, httpRecorder.Code)

			assertJSONBodyEqual(t, tc.expectedResponse.Body, httpRecorder.Body.Bytes())
		})
	}
	nefCtx.DeleteAf(af1.AfID)
	nefCtx.ResetCorreID()
}

func TestTrafficInfluenceOutboundCallsDoNotHoldAfDataLock(t *testing.T) {
	openapi.InterceptInnerHttp2Client(t, false)
	nefCtx := nefApp.Context()
	nefCtx.SetUdrDrUri("http://127.0.0.4:8000")

	newUDRSubscription := func(t *testing.T, afID string) (*nef_context.AfData, string) {
		t.Helper()

		tiSub := tiSub1ForAf1
		af := nefCtx.NewAf(afID)
		correID := nefCtx.NewCorreID()
		af.Mu.Lock()
		sub := af.NewSub(correID, &tiSub)
		sub.InfluID = "lock-test-influence"
		af.Subs[sub.SubID] = sub
		af.Mu.Unlock()
		nefCtx.AddAf(af)
		t.Cleanup(func() {
			nefCtx.DeleteAf(afID)
		})

		return af, sub.SubID
	}

	t.Run("POST", func(t *testing.T) {
		defer gock.Off()
		afID := "af-post-lock-test"
		af := nefCtx.NewAf(afID)
		nefCtx.AddAf(af)
		t.Cleanup(func() {
			nefCtx.DeleteAf(afID)
		})

		gock.New("http://127.0.0.4:8000/nudr-dr/v1").
			Put("/application-data/influenceData/.*").
			AddMatcher(afDataReadLockAvailableMatcher(t, af)).
			Reply(http.StatusNoContent)

		tiSub := tiSub1ForAf1
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		nefApp.Processor().PostTrafficInfluenceSubscription(c, afID, &tiSub)

		require.Equal(t, http.StatusCreated, recorder.Code)
	})

	t.Run("PUT", func(t *testing.T) {
		defer gock.Off()
		af, subID := newUDRSubscription(t, "af-put-lock-test")
		gock.New("http://127.0.0.4:8000/nudr-dr/v1").
			Put("/application-data/influenceData/.*").
			AddMatcher(afDataReadLockAvailableMatcher(t, af)).
			Reply(http.StatusNoContent)

		tiSub := tiSub2ForAf1
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		nefApp.Processor().PutIndividualTrafficInfluenceSubscription(c, af.AfID, subID, &tiSub)

		require.Equal(t, http.StatusOK, recorder.Code)
	})

	t.Run("PATCH", func(t *testing.T) {
		defer gock.Off()
		af, subID := newUDRSubscription(t, "af-patch-lock-test")
		gock.New("http://127.0.0.4:8000/nudr-dr/v1").
			Patch("/application-data/influenceData/.*").
			AddMatcher(afDataReadLockAvailableMatcher(t, af)).
			Reply(http.StatusNoContent)

		tiSubPatch := tiSubPatch1ForAf1
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		nefApp.Processor().PatchIndividualTrafficInfluenceSubscription(c, af.AfID, subID, &tiSubPatch)

		require.Equal(t, http.StatusOK, recorder.Code)
	})

	t.Run("DELETE", func(t *testing.T) {
		defer gock.Off()
		af, subID := newUDRSubscription(t, "af-delete-lock-test")
		gock.New("http://127.0.0.4:8000/nudr-dr/v1").
			Delete("/application-data/influenceData/.*").
			AddMatcher(afDataReadLockAvailableMatcher(t, af)).
			Reply(http.StatusNoContent)

		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		nefApp.Processor().DeleteIndividualTrafficInfluenceSubscription(c, af.AfID, subID)
		c.Writer.WriteHeaderNow()

		require.Equal(t, http.StatusNoContent, recorder.Code)
	})
}

func TestConcurrentInitialTrafficInfluenceSubscriptionsShareAf(t *testing.T) {
	requestArrived := make(chan struct{}, 2)
	releaseRequests := make(chan struct{})
	release := sync.OnceFunc(func() { close(releaseRequests) })
	udrServer := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		select {
		case requestArrived <- struct{}{}:
		case <-req.Context().Done():
			return
		}
		select {
		case <-releaseRequests:
			w.WriteHeader(http.StatusNoContent)
		case <-req.Context().Done():
		}
	}))
	udrServer.EnableHTTP2 = true
	udrServer.StartTLS()
	t.Cleanup(udrServer.Close)
	t.Cleanup(release)

	nefCtx := nefApp.Context()
	previousUdrDrURI := nefCtx.UdrDrUri()
	nefCtx.SetUdrDrUri(udrServer.URL)
	const afID = "af-concurrent-post-test"
	t.Cleanup(func() {
		nefCtx.DeleteAf(afID)
		nefCtx.SetUdrDrUri(previousUdrDrURI)
	})

	start := make(chan struct{})
	responses := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		tiSub := tiSub1ForAf1
		go func() {
			<-start
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			nefApp.Processor().PostTrafficInfluenceSubscription(c, afID, &tiSub)
			responses <- recorder
		}()
	}
	close(start)

	for range 2 {
		select {
		case <-requestArrived:
		case <-time.After(5 * time.Second):
			release()
			t.Fatal("timed out waiting for concurrent UDR requests")
		}
	}
	release()

	for range 2 {
		select {
		case recorder := <-responses:
			require.Equal(t, http.StatusCreated, recorder.Code)
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for concurrent POST responses")
		}
	}

	af := nefCtx.GetAf(afID)
	require.NotNil(t, af)
	af.Mu.RLock()
	defer af.Mu.RUnlock()
	require.Len(t, af.Subs, 2)
	require.Contains(t, af.Subs, "1")
	require.Contains(t, af.Subs, "2")
}

func afDataReadLockAvailableMatcher(t *testing.T, af *nef_context.AfData) gock.MatchFunc {
	t.Helper()

	return func(_ *http.Request, _ *gock.Request) (bool, error) {
		if af.Mu.TryRLock() {
			af.Mu.RUnlock()
		} else {
			t.Error("af.Mu is held while performing outbound network I/O")
		}
		return true, nil
	}
}

func initUDRDrPutTiDataStub(statusCode int) {
	gock.New("http://127.0.0.4:8000/nudr-dr/v1").
		Put("/application-data/influenceData/.*").
		Persist().
		Reply(statusCode)
}

func initUDRDrPatchTiDataStub(statusCode int) {
	gock.New("http://127.0.0.4:8000/nudr-dr/v1").
		Patch("/application-data/influenceData/.*").
		Persist().
		Reply(statusCode)
}

func initUDRDrDeleteTiDataStub(statusCode int) {
	gock.New("http://127.0.0.4:8000/nudr-dr/v1").
		Delete("/application-data/influenceData/.*").
		Persist().
		Reply(statusCode)
}

func initPCFPaPostAppSessionsStub(statusCode int) {
	asc3ForAf1 := &models.Pcf_PolAuth_AppSessionContext{
		AscReqData: &models.Pcf_PolAuth_AppSessionContextReqData{
			AfAppId: tiSub3ForAf1.AfAppId,
			AfRoutReq: &models.Pcf_PolAuth_AfRoutingRequirement{
				AppReloc:    tiSub3ForAf1.AppReloInd,
				RouteToLocs: tiSub3ForAf1.TrafficRoutes,
				TempVals:    tiSub3ForAf1.TempValidities,
			},
			UeIpv4:    tiSub3ForAf1.Ipv4Addr,
			UeIpv6:    tiSub3ForAf1.Ipv6Addr,
			UeMac:     tiSub3ForAf1.MacAddr,
			NotifUri:  tiSub3ForAf1.NotificationDestination,
			SuppFeat:  tiSub3ForAf1.SuppFeat,
			Dnn:       tiSub3ForAf1.Dnn,
			SliceInfo: tiSub3ForAf1.Snssai,
			// Supi: ,
		},
	}

	gock.New("http://127.0.0.7:8000/npcf-policyauthorization/v1").
		Post("/app-sessions").
		Persist().
		Reply(statusCode).
		SetHeader("Location", "http://127.0.0.7:8000/npcf-policyauthorization/v1/app-sessions/12345").
		JSON(asc3ForAf1)
}

func initPCFPaPatchAppSessionsStub(statusCode int) {
	gock.New("http://127.0.0.7:8000/npcf-policyauthorization/v1").
		Patch("/app-sessions/12345").
		Persist().
		Reply(statusCode)
}

func initPCFPaDeleteAppSessionsStub(statusCode int) {
	gock.New("http://127.0.0.7:8000/npcf-policyauthorization/v1").
		Post("/app-sessions/12345/delete").
		Persist().
		Reply(statusCode)
}

func assertJSONBodyEqual(t *testing.T, expectedBody interface{}, actualBody []byte) {
	t.Helper()

	if expectedBody == nil {
		require.Empty(t, len(actualBody))
		return
	}

	expectedJSON, err := json.Marshal(expectedBody)
	require.NoError(t, err)

	var expectedData, actualData interface{}
	require.NoError(t, json.Unmarshal(expectedJSON, &expectedData))
	require.NoError(t, json.Unmarshal(actualBody, &actualData))

	require.Equal(t, expectedData, actualData)
}

func TestTrafficInfluenceRejectsAFAcknowledgement(t *testing.T) {
	processor := nefApp.Processor()
	sub := tiSub1ForAf1
	sub.AfAckInd = true
	const afID = "af-unsupported-ack"
	require.Nil(t, nefApp.Context().GetAf(afID))
	for _, tc := range []struct {
		method string
		call   func(*gin.Context)
	}{
		{http.MethodPost, func(c *gin.Context) { processor.PostTrafficInfluenceSubscription(c, afID, &sub) }},
		{http.MethodPut, func(c *gin.Context) {
			processor.PutIndividualTrafficInfluenceSubscription(c, afID, "1", &sub)
		}},
		{http.MethodPatch, func(c *gin.Context) {
			processor.PatchIndividualTrafficInfluenceSubscription(c, afID, "1",
				&models.Nef_TrafInfl_TrafficInfluSubPatch{AfAckInd: true})
		}},
	} {
		t.Run(tc.method, func(t *testing.T) {
			c, w := newGinContext(t)
			tc.call(c)
			require.Equal(t, http.StatusBadRequest, w.Code)
			var problem models.ProblemDetails
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &problem))
			require.Equal(t, afAcknowledgementUnsupported, problem.Detail)
			require.Nil(t, nefApp.Context().GetAf(afID))
		})
	}
}

func TestTrafficInfluenceRejectsAddressPreservation(t *testing.T) {
	processor := nefApp.Processor()
	sub := tiSub1ForAf1
	sub.AddrPreserInd = true
	const afID = "af-unsupported-preservation"
	require.Nil(t, nefApp.Context().GetAf(afID))
	for _, tc := range []struct {
		method string
		call   func(*gin.Context)
	}{
		{http.MethodPost, func(c *gin.Context) { processor.PostTrafficInfluenceSubscription(c, afID, &sub) }},
		{http.MethodPut, func(c *gin.Context) {
			processor.PutIndividualTrafficInfluenceSubscription(c, afID, "1", &sub)
		}},
		{http.MethodPatch, func(c *gin.Context) {
			processor.PatchIndividualTrafficInfluenceSubscription(c, afID, "1",
				&models.Nef_TrafInfl_TrafficInfluSubPatch{AddrPreserInd: true})
		}},
	} {
		t.Run(tc.method, func(t *testing.T) {
			c, w := newGinContext(t)
			tc.call(c)
			require.Equal(t, http.StatusBadRequest, w.Code)
			var problem models.ProblemDetails
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &problem))
			require.Equal(t, "Address preservation is not supported", problem.Detail)
			require.Nil(t, nefApp.Context().GetAf(afID))
		})
	}
}

func TestTrafficInfluenceAcknowledgementNegotiation(t *testing.T) {
	openapi.InterceptInnerHttp2Client(t, false)
	initUDRDrPutTiDataStub(http.StatusNoContent)
	defer gock.Off()
	const afID = "af-ack-negotiation"
	t.Cleanup(func() {
		nefApp.Context().DeleteAf(afID)
		nefApp.Context().ResetCorreID()
	})
	processor := nefApp.Processor()
	sub := tiSub1ForAf1
	sub.SuppFeat = "4"
	c, w := newGinContext(t)
	processor.PostTrafficInfluenceSubscription(c, afID, &sub)
	require.Equal(t, http.StatusCreated, w.Code)
	var created models.Nef_TrafInfl_TrafficInfluSub
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	require.Equal(t, "0", created.SuppFeat)
	subID := path.Base(created.Self)

	replacement := tiSub1ForAf1
	replacement.SuppFeat = "1F"
	c, w = newGinContext(t)
	processor.PutIndividualTrafficInfluenceSubscription(c, afID, subID, &replacement)
	require.Equal(t, http.StatusOK, w.Code)
	var updated models.Nef_TrafInfl_TrafficInfluSub
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &updated))
	require.Equal(t, "0", updated.SuppFeat)

	c, w = newGinContext(t)
	processor.PatchIndividualTrafficInfluenceSubscription(c, afID, subID,
		&models.Nef_TrafInfl_TrafficInfluSubPatch{AfAckInd: true})
	require.Equal(t, http.StatusBadRequest, w.Code)
	c, w = newGinContext(t)
	processor.GetIndividualTrafficInfluenceSubscription(c, afID, subID)
	require.Equal(t, http.StatusOK, w.Code)
	var stored models.Nef_TrafInfl_TrafficInfluSub
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &stored))
	require.Equal(t, "0", stored.SuppFeat)
	require.False(t, stored.AfAckInd)
}
