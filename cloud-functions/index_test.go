package main

import (
	"os"
	"testing"
)

func TestConfigureEmbeddedGateway(t *testing.T) {
	t.Setenv("EDGEONE_BLOB_GATEWAY_URL", "")
	t.Setenv("EDGEONE_BLOB_GATEWAY_SECRET", "")
	oldURL, oldSecret := embeddedGatewayURL, embeddedGatewaySecret
	t.Cleanup(func() {
		embeddedGatewayURL = oldURL
		embeddedGatewaySecret = oldSecret
	})
	embeddedGatewayURL = "https://example.edgeone.cool"
	embeddedGatewaySecret = "gateway-secret"

	configureEmbeddedGateway()

	if got := os.Getenv("EDGEONE_BLOB_GATEWAY_URL"); got != embeddedGatewayURL {
		t.Fatalf("EDGEONE_BLOB_GATEWAY_URL = %q", got)
	}
	if got := os.Getenv("EDGEONE_BLOB_GATEWAY_SECRET"); got != embeddedGatewaySecret {
		t.Fatalf("EDGEONE_BLOB_GATEWAY_SECRET = %q", got)
	}
	if missing := missingEdgeOneConfiguration(); len(missing) != 0 {
		t.Fatalf("gateway configuration reported missing values: %v", missing)
	}
}
