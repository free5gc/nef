package sbi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/free5gc/nef/internal/context"
	"github.com/free5gc/nef/internal/sbi/consumer"
	"github.com/free5gc/nef/internal/sbi/notifier"
	"github.com/free5gc/nef/internal/sbi/processor"
	"github.com/free5gc/nef/pkg/factory"
	"github.com/free5gc/openapi/models"
	"github.com/free5gc/openapi/oauth"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type ownerTestApp struct {
	callbackOAuthApp
	proc *processor.Processor
}

func (a *ownerTestApp) Processor() *processor.Processor { return a.proc }
func (a *ownerTestApp) Consumer() *consumer.Consumer    { return nil }
func (a *ownerTestApp) Notifier() *notifier.Notifier    { return nil }

func TestAFResourceOwnerRoutes(t *testing.T) {
	const af = "provisioned-af"
	owner, other, issuer := uuid.NewString(), uuid.NewString(), uuid.NewString()
	key, err := oauth.GenerateRSAKeyPair("", "")
	require.NoError(t, err)
	cert := filepath.Join(t.TempDir(), "nrf.pem")
	_, err = oauth.GenerateCertificate("nrf", issuer, cert, &key.PublicKey, nil, key)
	require.NoError(t, err)
	a := &ownerTestApp{}
	a.cfg = &factory.Config{Configuration: &factory.Configuration{
		Sbi: &factory.Sbi{BindingIPv4: "127.0.0.1"}, NfInstanceId: uuid.NewString(),
		NrfUri: "http://127.0.0.10:8000", NrfCertPem: cert,
		AFResourceOwners: map[string]string{af: owner},
		ServiceList:      []factory.Service{{ServiceName: factory.ServiceTraffInflu}, {ServiceName: factory.ServiceNefPfd}},
	}}
	a.ctx, err = context.NewContext(a)
	require.NoError(t, err)
	require.NoError(t, a.ctx.SetOAuth2Required(true))
	a.proc, err = processor.NewProcessor(a)
	require.NoError(t, err)
	server, err := NewServer(a, "")
	require.NoError(t, err)
	record := a.ctx.GetOrCreateAf(af)
	token := func(subject, scope string) string {
		claims := jwt.MapClaims{"iss": issuer, "aud": "NEF", "exp": time.Now().Add(time.Minute).Unix(), "scope": scope}
		if subject != "" {
			claims["sub"] = subject
		}
		raw, signErr := jwt.NewWithClaims(jwt.SigningMethodRS512, claims).SignedString(key)
		require.NoError(t, signErr)
		return "Bearer " + raw
	}
	check := func(method, path, bearer string, want int, additionalHeaders ...string) {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), method, path, nil)
		req.Header.Set("Authorization", bearer)
		for _, header := range additionalHeaders {
			req.Header.Add("Authorization", header)
		}
		w := httptest.NewRecorder()
		server.router.ServeHTTP(w, req)
		require.Equal(t, want, w.Code, "%s %s", method, path)
		if want == http.StatusBadRequest || want == http.StatusUnauthorized || want == http.StatusForbidden {
			require.Equal(t, "application/problem+json", w.Header().Get("Content-Type"))
			var problem models.ProblemDetails
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &problem))
			require.Equal(t, int32(want), problem.Status)
			require.Equal(t, http.StatusText(want), problem.Title)
			require.NotEmpty(t, problem.Detail)
		}
		if want == http.StatusUnauthorized {
			require.Equal(t, `Bearer realm="nef"`, w.Header().Get("WWW-Authenticate"))
		} else {
			require.Empty(t, w.Header().Get("WWW-Authenticate"))
		}
	}
	for _, svc := range []struct{ prefix, scope, collection, param string }{
		{factory.TraffInfluResUriPrefix, factory.ServiceTraffInflu, "subscriptions", ":afID"},
		{factory.PfdMngResUriPrefix, factory.ServiceNefPfd, "transactions", ":scsAsID"},
	} {
		path := svc.prefix + "/" + af + "/" + svc.collection
		check(http.MethodGet, path, "", http.StatusUnauthorized)
		check(http.MethodGet, path, "Bearer invalid", http.StatusUnauthorized)
		check(http.MethodGet, path, token(owner, svc.scope), http.StatusBadRequest, token(owner, svc.scope))
		check(http.MethodGet, path, token(owner, "unrelated"), http.StatusUnauthorized)
		check(http.MethodGet, path, token("", svc.scope), http.StatusForbidden)
		check(http.MethodGet, path, token(owner, svc.scope), http.StatusOK)
		check(http.MethodGet, strings.Replace(path, af, "unmapped", 1), token(owner, svc.scope), http.StatusForbidden)
		// Existing records must survive every denied write, including collection deletion.
		sub := &context.AfSubscription{SubID: "sub", TiSub: &models.Nef_TrafInfl_TrafficInfluSub{Dnn: "internet"}}
		trans := &context.AfPfdTransaction{TransID: "transaction", ExtAppIDs: map[string]struct{}{"app": {}}}
		record.Subs[sub.SubID] = sub
		record.PfdTrans[trans.TransID] = trans
		foreign := token(other, svc.scope)
		for _, route := range server.router.Routes() {
			if strings.HasPrefix(route.Path, svc.prefix+"/") {
				target := strings.NewReplacer(svc.param, af, ":subID", "sub", ":transID", "transaction", ":appID", "app")
				check(route.Method, target.Replace(route.Path), foreign, http.StatusForbidden)
			}
		}
		require.Same(t, record, a.ctx.GetAf(af))
		require.Same(t, sub, record.Subs[sub.SubID])
		require.Equal(t, "internet", sub.TiSub.Dnn)
		require.Same(t, trans, record.PfdTrans[trans.TransID])
		require.Contains(t, trans.ExtAppIDs, "app")
		delete(record.Subs, sub.SubID)
		delete(record.PfdTrans, trans.TransID)
	}
	require.NoError(t, a.ctx.SetOAuth2Required(false))
	check(http.MethodGet, factory.PfdMngResUriPrefix+"/"+af+"/transactions", "", http.StatusOK)
}
