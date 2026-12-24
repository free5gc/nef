package util

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/free5gc/openapi/models"
	"github.com/free5gc/openapi/testutil"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type authorizationContext struct {
	enabled bool
	checked bool
}

func (c *authorizationContext) OAuth2Enabled() bool { return c.enabled }
func (c *authorizationContext) AuthorizationCheck(string, models.Nrf_NFMgmt_ServiceName) error {
	c.checked = true
	return nil
}

func TestOAuthTransportAuthorization(t *testing.T) {
	fixture := testutil.NewTLS(t)
	fixture.Configure(t, "https://nrf.example")
	for _, tc := range []struct {
		name         string
		enabled, tls bool
		status       int
	}{
		{"legacy HTTP", false, false, http.StatusOK},
		{"OAuth without TLS", true, false, http.StatusUnauthorized},
		{"OAuth with verified peer", true, true, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(response)
			c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
			c.Request.Header.Set("Authorization", "Bearer token")
			if tc.tls {
				c.Request.TLS = fixture.ConnectionState()
			}
			nf := &authorizationContext{enabled: tc.enabled}
			NewRouterAuthorizationCheck(models.Nrf_NFMgmt_ServiceName("test-service")).Check(c, nf)
			require.Equal(t, tc.status, response.Code)
			require.Equal(t, tc.status == http.StatusOK, nf.checked)
		})
	}
}
