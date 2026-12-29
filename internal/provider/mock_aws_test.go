package provider

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// testAccMockAws sets mock credentials and a mock STS in the environment.
// aws-sdk-go-base validates credentials with sts:GetCallerIdentity during provider
// Configure, so every mocked test needs it.
func testAccMockAws(t *testing.T) {
	stsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/xml")
		fmt.Fprint(w, `<GetCallerIdentityResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/">
  <GetCallerIdentityResult>
    <Arn>arn:aws:iam::123456789012:user/mock</Arn>
    <UserId>AIDAMOCKMOCKMOCKMOCK</UserId>
    <Account>123456789012</Account>
  </GetCallerIdentityResult>
  <ResponseMetadata><RequestId>00000000-0000-0000-0000-000000000000</RequestId></ResponseMetadata>
</GetCallerIdentityResponse>`)
	}))
	t.Cleanup(stsSrv.Close)

	t.Setenv("AWS_ENDPOINT_URL_STS", stsSrv.URL)
	t.Setenv("AWS_ACCESS_KEY_ID", "mock")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "mock")
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv("AWS_REGION", "us-east-1")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
}
