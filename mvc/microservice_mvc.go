package mvc

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/microservice"
	"github.com/ericsonweah/rawgo/primitives/security"
)

func (a *App) configureMicroserviceIntegration() error {
	if a == nil {
		return nil
	}
	a.localServices = make(map[string]*microservice.Service)
	a.ServiceRegistry = microservice.NewInMemoryRegistry()
	a.Saga = microservice.NewSagaOrchestrator()

	secretBytes := []byte("rawgo-mvc-default-service-secret")
	var prevSecrets [][]byte
	if a.Config != nil {
		if raw := strings.TrimSpace(a.Config.Secret("APP_SECRET").Expose()); len(raw) >= 16 {
			if derived, err := security.DeriveKey([]byte(raw), "rawgo-mvc-microservice-hmac", 32); err == nil {
				secretBytes = derived
			}
		}
		if prev := strings.TrimSpace(a.Config.Secret("APP_PREVIOUS_SECRET").Expose()); len(prev) >= 16 {
			if derivedPrev, err := security.DeriveKey([]byte(prev), "rawgo-mvc-microservice-hmac", 32); err == nil {
				prevSecrets = append(prevSecrets, derivedPrev)
			}
		}
	}

	appName := "rawgo-mvc"
	if a.Config != nil {
		appName = a.Config.String("APP_NAME", "rawgo-mvc")
	}
	auth, err := microservice.NewServiceAuthenticator(microservice.ServiceAuthConfig{
		ServiceID:       appName,
		PrimarySecret:   secretBytes,
		PreviousSecrets: prevSecrets,
	})
	if err != nil {
		return err
	}
	a.ServiceAuth = auth

	client, err := microservice.NewClient(microservice.ClientConfig{
		CallerService: appName,
		Resolver:      a.ServiceRegistry,
		LoadBalancer:  microservice.NewLeastLoadedBalancer(),
		Authenticator: a.ServiceAuth,
		RetryPolicy:   microservice.DefaultRetryPolicy(),
	})
	if err != nil {
		return err
	}
	a.ServiceClient = client

	spoolDir := ""
	if strings.TrimSpace(a.DataDir) != "" {
		spoolDir = filepath.Join(a.DataDir, "microservice", "events")
	}
	broker, err := microservice.NewEventBroker(microservice.EventBrokerConfig{
		SpoolDir: spoolDir,
	})
	if err != nil {
		return err
	}
	a.ServiceBroker = broker

	if a.Health != nil {
		a.Health.Register("microservice", func(_ context.Context) error {
			if a.ServiceRegistry == nil || a.ServiceClient == nil || a.ServiceBroker == nil {
				return errors.New("microservice subsystem not initialized")
			}
			return nil
		})
	}
	return nil
}

// NewMicroservice constructs a standalone *microservice.Service pre-configured with the MVC
// application's ServiceRegistry, ServiceAuthenticator keyring, and redacting logger, and
// registers it for hybrid in-process or network invocation.
func (a *App) NewMicroservice(name, version string) (*microservice.Service, error) {
	if a == nil {
		return nil, errors.New("mvc: App is nil")
	}
	env := "development"
	if a.Config != nil {
		env = a.Config.String("APP_ENV", "development")
	}
	svc, err := microservice.NewService(microservice.ServiceConfig{
		Name:          name,
		Version:       version,
		Environment:   env,
		Authenticator: a.ServiceAuth,
		Registry:      a.ServiceRegistry,
	})
	if err != nil {
		return nil, err
	}
	a.localServicesMu.Lock()
	a.localServices[strings.TrimSpace(name)] = svc
	a.localServicesMu.Unlock()
	return svc, nil
}

// MountMicroservice mounts a *microservice.Service onto the MVC HTTP Router under prefix
// and registers it in the MVC hybrid service catalog.
func (a *App) MountMicroservice(prefix string, svc *microservice.Service) {
	if a == nil || svc == nil {
		return
	}
	a.localServicesMu.Lock()
	a.localServices[svc.Name()] = svc
	a.localServicesMu.Unlock()
	if a.Router != nil && strings.TrimSpace(prefix) != "" {
		a.Router.Mount(prefix, svc)
	}
}

// CallService invokes a microservice endpoint either in-process (when registered locally without a
// separate network listener) or over the network via a.ServiceClient, emitting MVC metrics and events.
func (a *App) CallService(ctx context.Context, serviceName, endpointOrPath, version string, payload any, opts microservice.CallOptions) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	started := time.Now()
	svcName := strings.TrimSpace(serviceName)

	a.localServicesMu.RLock()
	localSvc := a.localServices[svcName]
	a.localServicesMu.RUnlock()

	var respBody []byte
	var callErr error
	mode := "network"

	// Hybrid execution: if the service is registered locally in-process and not bound to an external port,
	// invoke CallLocal directly; otherwise use the network ServiceClient.
	if localSvc != nil && localSvc.Addr() == "" {
		mode = "local"
		respBody, callErr = localSvc.CallLocal(ctx, endpointOrPath, version, payload)
	} else {
		if opts.Version == "" {
			opts.Version = version
		}
		path := endpointOrPath
		if !strings.HasPrefix(path, "/") {
			path = "/rpc/" + path
		}
		resp, err := a.ServiceClient.Call(ctx, svcName, http.MethodPost, path, payload, opts)
		if err != nil {
			callErr = err
		} else if resp != nil {
			respBody = resp.Body
		}
	}

	durMS := float64(time.Since(started).Microseconds()) / 1000.0
	if a.Metrics != nil {
		a.Metrics.Counter("rawgo_microservice_calls_total").Inc()
		if callErr != nil {
			a.Metrics.Counter("rawgo_microservice_errors_total").Inc()
		}
	}
	if a.Events != nil {
		evName := "microservice.call.completed"
		meta := map[string]any{
			"service":     svcName,
			"endpoint":    endpointOrPath,
			"mode":        mode,
			"duration_ms": durMS,
		}
		if callErr != nil {
			evName = "microservice.call.failed"
			meta["error"] = callErr.Error()
		}
		_ = a.Events.Publish(ctx, event.Event{
			Name:     evName,
			Source:   "microservice",
			Metadata: meta,
		})
	}
	return respBody, callErr
}

// ExecuteSaga coordinates a multi-step distributed Saga workflow using a.Saga and emits MVC telemetry.
func (a *App) ExecuteSaga(ctx context.Context, sagaID, name string, initialState map[string]any, steps []microservice.SagaStep) (*microservice.SagaReport, error) {
	if a == nil || a.Saga == nil {
		return nil, errors.New("mvc: SagaOrchestrator is not initialized")
	}
	rep, err := a.Saga.Execute(ctx, sagaID, name, initialState, steps)
	if a.Metrics != nil {
		a.Metrics.Counter("rawgo_microservice_sagas_total").Inc()
		if err != nil {
			a.Metrics.Counter("rawgo_microservice_saga_compensations_total").Inc()
		}
	}
	if a.Events != nil && rep != nil {
		evName := "microservice.saga." + string(rep.Status)
		_ = a.Events.Publish(ctx, event.Event{
			Name:    evName,
			Source:  "microservice",
			Payload: rep,
			Metadata: map[string]any{
				"saga_id":     rep.SagaID,
				"name":        rep.Name,
				"status":      string(rep.Status),
				"failed_step": rep.FailedStep,
			},
		})
	}
	return rep, err
}
