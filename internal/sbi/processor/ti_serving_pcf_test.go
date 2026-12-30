package processor

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"path"
	"testing"

	"github.com/free5gc/openapi"
	"github.com/free5gc/openapi/models"
	"github.com/gin-gonic/gin"
	"github.com/h2non/gock"
	"github.com/stretchr/testify/require"
)

// With several PCFs, only the one that serves the PDU session accepts its application session. The BSF
// knows which one it is (3GPP TS 29.513 clause 5.5.3.2). Later requests must reach the same PCF.
func TestTrafficInfluenceUsesServingPCF(t *testing.T) {
	const (
		disc     = "http://127.0.0.10:8000/nnrf-disc/v1"
		bsf      = "http://127.0.0.15:8000/nbsf-management/v1"
		sessions = "/npcf-policyauthorization/v1/app-sessions"
		anyPcf   = "http://127.0.0.7:8000" // the PCF for requests without a known PCF
		pcfB     = "http://127.0.0.17:8000"
		pcfC     = "http://127.0.0.27:8000"
	)
	nrfFinds := func(param, value string, service models.Nrf_NFMgmt_ServiceName, ips ...string) {
		var result models.Nrf_NFDisc_SearchResult
		for _, ip := range ips {
			result.NfInstances = append(result.NfInstances, models.Nrf_NFDisc_NFProfile{
				NfInstanceId: value, NfStatus: models.Nrf_NFMgmt_NFStatus_REGISTERED,
				NfServices: []models.Nrf_NFDisc_NFService{{
					ServiceInstanceId: "1", ServiceName: service, Scheme: models.UriScheme_HTTP,
					NfServiceStatus: models.Nrf_NFMgmt_NFServiceStatus_REGISTERED,
					IpEndPoints:     []models.Nrf_NFMgmt_IpEndPoint{{Ipv4Address: ip, Port: 8000}},
				}},
			})
		}
		gock.New(disc).Get("/nf-instances").MatchParam(param, "^"+value+"$").Persist().Reply(http.StatusOK).JSON(result)
	}
	binding := func(pcfID string) func(*gock.Request) {
		return func(r *gock.Request) {
			r.Reply(http.StatusOK).JSON(models.Bsf_Mgmt_PcfBinding{PcfId: pcfID, Dnn: "internet"})
		}
	}
	status := func(code int) func(*gock.Request) { return func(r *gock.Request) { r.Reply(code) } }
	noAnswer := func(r *gock.Request) { r.ReplyError(errors.New("connection refused")) }

	for _, tc := range []struct {
		name      string
		bsf       []func(*gock.Request) // its answers for the POST and the PUT, none without a BSF
		post, put string                // the PCF that must get them
		rejected  bool
	}{
		{"binding", []func(*gock.Request){binding("pcf-b"), binding("pcf-c")}, pcfB, pcfC, false},
		{"PCF of the binding is gone", []func(*gock.Request){binding("pcf-d"), binding("pcf-d")}, anyPcf, anyPcf, false},
		{"no binding", []func(*gock.Request){status(204), status(204)}, anyPcf, anyPcf, false},
		{"no BSF", nil, anyPcf, anyPcf, false},
		{"no answer of the BSF", []func(*gock.Request){noAnswer, noAnswer}, anyPcf, anyPcf, false},
		{"error of the BSF", []func(*gock.Request){status(500)}, anyPcf, anyPcf, true}, // 3GPP TS 29.522 clause 4.4.7.2
	} {
		t.Run(tc.name, func(t *testing.T) {
			openapi.InterceptInnerHttp2Client(t, false)
			gock.Flush()
			t.Cleanup(gock.Off)
			nefCtx := nefApp.Context()
			previous := nefCtx.PcfPaUri()
			nefCtx.SetPcfPaUri(anyPcf)
			t.Cleanup(func() {
				nefCtx.SetPcfPaUri(previous)
				nefCtx.DeleteAf("af1")
				nefCtx.ResetCorreID()
			})

			if tc.bsf == nil {
				nrfFinds("target-nf-type", "BSF", models.Nrf_NFMgmt_ServiceName_NBSF_MANAGEMENT)
			} else {
				nrfFinds("target-nf-type", "BSF", models.Nrf_NFMgmt_ServiceName_NBSF_MANAGEMENT, "127.0.0.15")
			}
			nrfFinds("target-nf-instance-id", "pcf-b", models.Nrf_NFMgmt_ServiceName_NPCF_POLICYAUTHORIZATION, "127.0.0.17")
			nrfFinds("target-nf-instance-id", "pcf-c", models.Nrf_NFMgmt_ServiceName_NPCF_POLICYAUTHORIZATION, "127.0.0.27")
			nrfFinds("target-nf-instance-id", "pcf-d", models.Nrf_NFMgmt_ServiceName_NPCF_POLICYAUTHORIZATION)
			for _, answer := range tc.bsf {
				answer(gock.New(bsf).Get("/pcfBindings").MatchParam("ipv4Addr", "^10.60.0.10$").
					MatchParam("dnn", "^internet$").MatchParam("snssai", "010203"))
			}
			for _, pcf := range []string{tc.post, tc.put} {
				gock.New(pcf).Post(sessions+"$").Reply(http.StatusCreated).
					SetHeader("Location", pcf+sessions+"/imsi-1").JSON(models.Pcf_PolAuth_AppSessionContext{})
			}
			gock.New(tc.put).Patch(sessions + "/imsi-1$").Reply(http.StatusOK).JSON(models.Pcf_PolAuth_AppSessionContext{})
			gock.New(tc.put).Post(sessions + "/imsi-1/delete$").Reply(http.StatusNoContent)

			send := func(want int, handle func(c *gin.Context)) *httptest.ResponseRecorder {
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				handle(c)
				require.Equal(t, want, c.Writer.Status(), rec.Body.String())
				return rec
			}
			sub, update, p := tiSub3ForAf1, tiSub3ForAf1, nefApp.Processor()
			post := func(c *gin.Context) { p.PostTrafficInfluenceSubscription(c, "af1", &sub) }
			if tc.rejected {
				send(http.StatusInternalServerError, post)
				require.Empty(t, nefCtx.GetAf("af1").Subs)
				return
			}
			subID := path.Base(send(http.StatusCreated, post).Header().Get("Location"))
			send(http.StatusOK, func(c *gin.Context) {
				p.PutIndividualTrafficInfluenceSubscription(c, "af1", subID, &update)
			})
			send(http.StatusOK, func(c *gin.Context) {
				p.PatchIndividualTrafficInfluenceSubscription(c, "af1", subID,
					&models.Nef_TrafInfl_TrafficInfluSubPatch{TrafficRoutes: sub.TrafficRoutes})
			})
			send(http.StatusNoContent, func(c *gin.Context) { p.DeleteIndividualTrafficInfluenceSubscription(c, "af1", subID) })
		})
	}
}
