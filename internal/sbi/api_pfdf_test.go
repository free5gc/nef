package sbi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	nfcontext "github.com/free5gc/nef/internal/context"
	"github.com/free5gc/nef/internal/sbi/notifier"
	"github.com/free5gc/nef/internal/sbi/processor"
	"github.com/free5gc/nef/pkg/factory"
	"github.com/free5gc/openapi/models"
	"github.com/stretchr/testify/require"
)

type pfdfTestApp struct {
	ownerTestApp
	notifier *notifier.Notifier
}

func (a *pfdfTestApp) Notifier() *notifier.Notifier { return a.notifier }

func TestPFDSubscriptionApplicationIDs(t *testing.T) {
	app := &pfdfTestApp{}
	app.cfg = &factory.Config{Configuration: &factory.Configuration{
		Sbi:         &factory.Sbi{BindingIPv4: "127.0.0.1"},
		ServiceList: []factory.Service{{ServiceName: factory.ServiceNefPfd}},
	}}
	var err error
	app.ctx, err = nfcontext.NewContext(app)
	require.NoError(t, err)
	app.notifier, err = notifier.NewNotifier(false)
	require.NoError(t, err)
	app.proc, err = processor.NewProcessor(app)
	require.NoError(t, err)
	server, err := NewServer(app, "")
	require.NoError(t, err)

	const path = factory.NefPfdMngResUriPrefix + "/subscriptions"
	post := func(ids string) *httptest.ResponseRecorder {
		body := `{"notifyUri":"https://smf.example/notify","supportedFeatures":"0"` + ids + `}`
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		server.router.ServeHTTP(w, req)
		return w
	}
	for _, tc := range []struct {
		name   string
		ids    string
		status int
		cause  string
	}{
		{"empty", `,"applicationIds":[]`, http.StatusBadRequest, "INVALID_MSG_FORMAT"},
		{"null", `,"applicationIds":null`, http.StatusBadRequest, "INVALID_MSG_FORMAT"},
		{"unfiltered", "", http.StatusForbidden, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := post(tc.ids)
			require.Equal(t, tc.status, w.Code)
			require.Empty(t, w.Header().Get("Location"))
			require.Equal(t, "application/problem+json", w.Header().Get("Content-Type"))
			var pd models.ProblemDetails
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &pd))
			require.Equal(t, int32(tc.status), pd.Status)
			require.Equal(t, tc.cause, pd.Cause)
			require.Contains(t, pd.Detail, "applicationIds")
		})
	}

	// None of the rejected requests should allocate a subscription ID.
	w := post(`,"applicationIds":["app1","app2"]`)
	require.Equal(t, http.StatusCreated, w.Code)
	require.Equal(t, app.cfg.SbiUri()+path+"/1", w.Header().Get("Location"))
	var sub models.Nef_PFDMgmt_PfdSubscription
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &sub))
	require.Equal(t, []string{"app1", "app2"}, sub.ApplicationIds)
	require.NoError(t, app.notifier.PfdChangeNotifier.DeletePfdSub("1"))
}
