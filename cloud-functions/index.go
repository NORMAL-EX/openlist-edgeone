package main

import (
	"encoding/json"
	"net/http"
	"os"
	"sync/atomic"
	"time"

	"github.com/OpenListTeam/OpenList/v4/cmd/flags"
	_ "github.com/OpenListTeam/OpenList/v4/drivers/189pc"
	_ "github.com/OpenListTeam/OpenList/v4/drivers/alias"
	_ "github.com/OpenListTeam/OpenList/v4/drivers/alist_v3"
	_ "github.com/OpenListTeam/OpenList/v4/drivers/onedrive"
	_ "github.com/OpenListTeam/OpenList/v4/drivers/onedrive_app"
	_ "github.com/OpenListTeam/OpenList/v4/internal/archive"
	"github.com/OpenListTeam/OpenList/v4/internal/bootstrap"
	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	log "github.com/sirupsen/logrus"
)

const edgeOneListenAddress = ":9000"

const defaultFrontendCDN = "https://cdn.jsdelivr.net/npm/@openlist-frontend/openlist-frontend@4.2.4/dist"

// These values are optionally populated with -ldflags at deployment build
// time. EdgeOne's current Go framework runtime does not expose project
// environment variables to the process, unlike its handler-mode builder.
var (
	embeddedGatewayURL    string
	embeddedGatewaySecret string
)

func main() {
	configureEdgeOneDefaults()
	handler := newSwitchHandler(startingHandler())
	serverErrors := make(chan error, 1)
	go func() {
		serverErrors <- http.ListenAndServe(edgeOneListenAddress, handler)
	}()

	if missing := missingEdgeOneConfiguration(); len(missing) > 0 {
		handler.Store(configurationErrorHandler(missing))
		log.Fatalf("EdgeOne HTTP server stopped: %v", <-serverErrors)
		return
	}

	for {
		if err := bootstrap.InitWithError(); err == nil {
			break
		} else {
			log.Errorf("OpenList initialization failed; retrying in 5 seconds: %v", err)
			handler.Store(retryingHandler())
		}
		select {
		case err := <-serverErrors:
			log.Fatalf("EdgeOne HTTP server stopped during initialization: %v", err)
		case <-time.After(5 * time.Second):
		}
	}
	defer bootstrap.Release()

	// EdgeOne terminates TLS and exposes only the HTTP framework listener.
	conf.Conf.Scheme.Address = "0.0.0.0"
	conf.Conf.Scheme.HttpPort = 9000
	conf.Conf.Scheme.HttpsPort = -1
	conf.Conf.Scheme.UnixFile = ""
	conf.Conf.S3.Enable = false
	conf.Conf.FTP.Enable = false
	conf.Conf.SFTP.Enable = false

	bootstrap.InitRuntime()
	router := bootstrap.NewHTTPRouter()
	handler.Store(router)
	log.Fatalf("EdgeOne HTTP server stopped: %v", <-serverErrors)
}

func missingEdgeOneConfiguration() []string {
	missing := make([]string, 0, 2)
	hasGateway := os.Getenv("EDGEONE_BLOB_GATEWAY_URL") != "" && os.Getenv("EDGEONE_BLOB_GATEWAY_SECRET") != ""
	if !hasGateway && os.Getenv("EDGEONE_BLOB_TOKEN") == "" && os.Getenv("PAGES_BLOB_DEPLOY_CREDENTIAL") == "" {
		missing = append(missing, "EDGEONE_BLOB_TOKEN or PAGES_BLOB_DEPLOY_CREDENTIAL")
	}
	if !hasGateway && os.Getenv("EDGEONE_PROJECT_ID") == "" && os.Getenv("PAGES_PROJECT_ID") == "" {
		missing = append(missing, "EDGEONE_PROJECT_ID or PAGES_PROJECT_ID")
	}
	return missing
}

func configurationErrorHandler(missing []string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code":    "EDGEONE_CONFIGURATION_MISSING",
			"message": "OpenList cannot access EdgeOne Blob because required runtime configuration is missing.",
			"missing": missing,
		})
	})
}

func startingHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Retry-After", "3")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code":    "OPENLIST_STARTING",
			"message": "OpenList is loading its EdgeOne Blob database.",
		})
	})
}

func retryingHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Retry-After", "5")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code":    "OPENLIST_INITIALIZATION_RETRY",
			"message": "OpenList is retrying its EdgeOne Blob database connection.",
		})
	})
}

type switchHandler struct {
	current atomic.Value
}

type handlerBox struct {
	handler http.Handler
}

func newSwitchHandler(initial http.Handler) *switchHandler {
	handler := &switchHandler{}
	handler.Store(initial)
	return handler
}

func (h *switchHandler) Store(handler http.Handler) {
	h.current.Store(handlerBox{handler: handler})
}

func (h *switchHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.current.Load().(handlerBox).handler.ServeHTTP(w, r)
}

func configureEdgeOneDefaults() {
	configureEmbeddedGateway()

	dataDir := os.Getenv("OPENLIST_DATA_DIR")
	if dataDir == "" {
		dataDir = "/tmp/openlist"
	}
	flags.DataDir = dataDir

	if os.Getenv("OPENLIST_ADMIN_USERNAME") == "" {
		_ = os.Setenv("OPENLIST_ADMIN_USERNAME", "admin")
	}
	if os.Getenv("OPENLIST_DB_TYPE") == "" {
		_ = os.Setenv("OPENLIST_DB_TYPE", "edgeoneblob")
	}
	if os.Getenv("OPENLIST_CDN") == "" {
		_ = os.Setenv("OPENLIST_CDN", defaultFrontendCDN)
	}
	if os.Getenv("OPENLIST_LOG_ENABLE") == "" {
		_ = os.Setenv("OPENLIST_LOG_ENABLE", "false")
	}
}

func configureEmbeddedGateway() {
	if os.Getenv("EDGEONE_BLOB_GATEWAY_URL") == "" && embeddedGatewayURL != "" {
		_ = os.Setenv("EDGEONE_BLOB_GATEWAY_URL", embeddedGatewayURL)
	}
	if os.Getenv("EDGEONE_BLOB_GATEWAY_SECRET") == "" && embeddedGatewaySecret != "" {
		_ = os.Setenv("EDGEONE_BLOB_GATEWAY_SECRET", embeddedGatewaySecret)
	}
}
