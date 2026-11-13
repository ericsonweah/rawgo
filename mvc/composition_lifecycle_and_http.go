package mvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/primitives/observe"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/validation"
)

// LifecycleState represents the explicit state of an MVC App instance.
type LifecycleState string

const (
	StateConstructed LifecycleState = "constructed"
	StateBooting     LifecycleState = "booting"
	StateStarting    LifecycleState = "starting"
	StateReady       LifecycleState = "ready"
	StateFailed      LifecycleState = "failed"
	StateStopping    LifecycleState = "stopping"
	StateStopped     LifecycleState = "stopped"
)

// RunMode specifies which runtime capabilities should be activated by StartWithOptions.
type RunMode string

const (
	// ModeFull starts HTTP readiness, migrations, and all configured background workers.
	ModeFull RunMode = "full"
	// ModeHTTP starts migrations and event/telemetry workers required by HTTP requests without starting background job or cron schedulers.
	ModeHTTP RunMode = "http"
	// ModeWorker starts migrations, queue workers, mail queue, and schedulers without requiring HTTP server listeners.
	ModeWorker RunMode = "worker"
	// ModeCLI runs a lightweight one-shot CLI/command environment without starting background queue workers or periodic schedulers.
	ModeCLI RunMode = "cli"
)

var (
	// ErrDuplicateService indicates a service or module name was registered more than once.
	ErrDuplicateService = errors.New("mvc: duplicate service or module registration")
	// ErrMissingDependency indicates a service or module declares a dependency that is not registered.
	ErrMissingDependency = errors.New("mvc: missing required dependency")
	// ErrDependencyCycle indicates a circular dependency among services or modules.
	ErrDependencyCycle = errors.New("mvc: circular dependency detected")
	// ErrInvalidLifecycleTransition indicates an operation is not legal in the current LifecycleState.
	ErrInvalidLifecycleTransition = errors.New("mvc: invalid application lifecycle state transition")
)

// ServiceLifetime defines the instantiation scope of a service in a Container.
type ServiceLifetime int

const (
	// LifetimeSingleton constructs the service at most once per Container and caches the instance.
	LifetimeSingleton ServiceLifetime = iota
	// LifetimeScoped constructs the service once per child Scope (for example, per request or job).
	LifetimeScoped
	// LifetimeTransient constructs a fresh instance on every Resolve call.
	LifetimeTransient
)

// ServiceRegistration defines an explicit dependency-injected service within a Container.
type ServiceRegistration struct {
	Name             string
	Lifetime         ServiceLifetime
	DependsOn        []string
	Eager            bool
	OwnedByFramework bool
	Factory          func(ctx context.Context, c *Container) (any, error)
	Close            func(ctx context.Context, instance any) error
}

type builtInstance struct {
	name  string
	value any
	close func(ctx context.Context, instance any) error
	owned bool
}

// Container provides explicit, cycle-checked service construction and lifetime management.
// Unlike reflection-based injectors, dependencies and scopes are declared explicitly and
// validated before the application enters its request-serving hot path.
type Container struct {
	mu          sync.RWMutex
	parent      *Container
	defs        map[string]ServiceRegistration
	order       []string
	singletons  map[string]any
	scoped      map[string]any
	constructed []builtInstance
	closed      bool
}

// NewContainer creates a new root service Container.
func NewContainer() *Container {
	return &Container{
		defs:       make(map[string]ServiceRegistration),
		singletons: make(map[string]any),
		scoped:     make(map[string]any),
	}
}

// Provide registers a service definition in the Container, returning ErrDuplicateService
// if the name is already registered.
func (c *Container) Provide(reg ServiceRegistration) error {
	name := strings.TrimSpace(reg.Name)
	if name == "" {
		return errors.New("mvc: service registration name must not be empty")
	}
	if reg.Factory == nil {
		return fmt.Errorf("mvc: service %q factory must not be nil", name)
	}
	reg.Name = name

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return errors.New("mvc: container is closed")
	}
	if _, exists := c.defs[name]; exists {
		return fmt.Errorf("%w: %q", ErrDuplicateService, name)
	}
	c.defs[name] = reg
	c.order = append(c.order, name)
	return nil
}

// ProvideTyped registers a strongly typed service factory under name.
func ProvideTyped[T any](
	c *Container,
	name string,
	lifetime ServiceLifetime,
	dependsOn []string,
	factory func(ctx context.Context, c *Container) (T, error),
	closer func(ctx context.Context, val T) error,
) error {
	if c == nil {
		return errors.New("mvc: nil Container")
	}
	if factory == nil {
		return fmt.Errorf("mvc: service %q factory must not be nil", name)
	}
	var closeFn func(context.Context, any) error
	if closer != nil {
		closeFn = func(ctx context.Context, raw any) error {
			if typed, ok := raw.(T); ok {
				return closer(ctx, typed)
			}
			return nil
		}
	}
	return c.Provide(ServiceRegistration{
		Name:             name,
		Lifetime:         lifetime,
		DependsOn:        dependsOn,
		OwnedByFramework: true,
		Factory: func(ctx context.Context, c *Container) (any, error) {
			return factory(ctx, c)
		},
		Close: closeFn,
	})
}

// Validate checks that all declared service dependencies exist and that the dependency
// graph is a valid DAG with zero cycles, returning the topological build order.
func (c *Container) Validate() ([]string, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.topologicalOrderLocked()
}

func (c *Container) topologicalOrderLocked() ([]string, error) {
	// Verify all dependencies exist
	for _, name := range c.order {
		reg := c.defs[name]
		for _, dep := range reg.DependsOn {
			dep = strings.TrimSpace(dep)
			if _, ok := c.defs[dep]; !ok {
				return nil, fmt.Errorf("%w: service %q requires unregistered service %q", ErrMissingDependency, name, dep)
			}
		}
	}

	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)
	state := make(map[string]int, len(c.order))
	var path []string
	var sorted []string

	var dfs func(node string) error
	dfs = func(node string) error {
		state[node] = visiting
		path = append(path, node)
		reg := c.defs[node]
		for _, dep := range reg.DependsOn {
			dep = strings.TrimSpace(dep)
			switch state[dep] {
			case visiting:
				cycleStart := 0
				for i, p := range path {
					if p == dep {
						cycleStart = i
						break
					}
				}
				cycleChain := append(append([]string(nil), path[cycleStart:]...), dep)
				return fmt.Errorf("%w: %s", ErrDependencyCycle, strings.Join(cycleChain, " -> "))
			case unvisited:
				if err := dfs(dep); err != nil {
					return err
				}
			}
		}
		path = path[:len(path)-1]
		state[node] = visited
		sorted = append(sorted, node)
		return nil
	}

	for _, name := range c.order {
		if state[name] == unvisited {
			if err := dfs(name); err != nil {
				return nil, err
			}
		}
	}
	return sorted, nil
}

// BootEager validates the dependency graph and constructs all singletons (or eager services)
// in topological dependency order. If any factory fails, already-constructed instances are
// closed in reverse order before returning the error.
func (c *Container) BootEager(ctx context.Context) error {
	sorted, err := c.Validate()
	if err != nil {
		return err
	}
	for _, name := range sorted {
		c.mu.RLock()
		reg := c.defs[name]
		c.mu.RUnlock()
		if reg.Lifetime == LifetimeSingleton || reg.Eager {
			if _, err := c.Resolve(ctx, name); err != nil {
				_ = c.Close(ctx)
				return err
			}
		}
	}
	return nil
}

// NewScope creates a child Container scope for per-request or per-job LifetimeScoped services
// while sharing root LifetimeSingleton instances.
func (c *Container) NewScope() *Container {
	root := c
	if c.parent != nil {
		root = c.parent
	}
	return &Container{
		parent: root,
		scoped: make(map[string]any),
	}
}

// Resolve resolves a service by name, checking for runtime dependency cycles and caching
// singletons or scoped instances according to their ServiceLifetime.
func (c *Container) Resolve(ctx context.Context, name string) (any, error) {
	return c.resolveInternal(ctx, strings.TrimSpace(name), nil)
}

// ResolveTyped resolves a service by name and asserts it to type T.
func ResolveTyped[T any](ctx context.Context, c *Container, name string) (T, error) {
	var zero T
	if c == nil {
		return zero, errors.New("mvc: nil Container")
	}
	val, err := c.Resolve(ctx, name)
	if err != nil {
		return zero, err
	}
	typed, ok := val.(T)
	if !ok {
		return zero, fmt.Errorf("mvc: service %q has type %T, want %T", name, val, zero)
	}
	return typed, nil
}

func (c *Container) resolveInternal(ctx context.Context, name string, stack []string) (any, error) {
	for idx, s := range stack {
		if s == name {
			chain := append(append([]string(nil), stack[idx:]...), name)
			return nil, fmt.Errorf("%w: %s", ErrDependencyCycle, strings.Join(chain, " -> "))
		}
	}

	root := c
	if c.parent != nil {
		root = c.parent
	}

	root.mu.RLock()
	if root.closed {
		root.mu.RUnlock()
		return nil, errors.New("mvc: container is closed")
	}
	reg, ok := root.defs[name]
	if !ok {
		root.mu.RUnlock()
		return nil, fmt.Errorf("%w: %q", ErrMissingDependency, name)
	}
	if reg.Lifetime == LifetimeSingleton {
		if existing, found := root.singletons[name]; found {
			root.mu.RUnlock()
			return existing, nil
		}
	}
	root.mu.RUnlock()

	if reg.Lifetime == LifetimeScoped {
		c.mu.RLock()
		if existing, found := c.scoped[name]; found {
			c.mu.RUnlock()
			return existing, nil
		}
		c.mu.RUnlock()
	}

	nextStack := append(stack, name)
	for _, dep := range reg.DependsOn {
		if _, err := c.resolveInternal(ctx, strings.TrimSpace(dep), nextStack); err != nil {
			return nil, err
		}
	}

	val, err := reg.Factory(ctx, c)
	if err != nil {
		return nil, fmt.Errorf("mvc: constructing service %q: %w", name, err)
	}

	switch reg.Lifetime {
	case LifetimeSingleton:
		root.mu.Lock()
		if existing, found := root.singletons[name]; found {
			root.mu.Unlock()
			if reg.Close != nil && reg.OwnedByFramework {
				_ = reg.Close(ctx, val)
			}
			return existing, nil
		}
		root.singletons[name] = val
		root.constructed = append(root.constructed, builtInstance{
			name:  name,
			value: val,
			close: reg.Close,
			owned: reg.OwnedByFramework,
		})
		root.mu.Unlock()
	case LifetimeScoped:
		c.mu.Lock()
		if existing, found := c.scoped[name]; found {
			c.mu.Unlock()
			if reg.Close != nil && reg.OwnedByFramework {
				_ = reg.Close(ctx, val)
			}
			return existing, nil
		}
		c.scoped[name] = val
		c.constructed = append(c.constructed, builtInstance{
			name:  name,
			value: val,
			close: reg.Close,
			owned: reg.OwnedByFramework,
		})
		c.mu.Unlock()
	}

	return val, nil
}

// Close closes all framework-owned instances constructed in this Container (or Scope)
// in reverse construction order. Application-owned instances (OwnedByFramework == false)
// are never closed by the Container.
func (c *Container) Close(ctx context.Context) error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	items := append([]builtInstance(nil), c.constructed...)
	c.constructed = nil
	c.singletons = make(map[string]any)
	c.scoped = make(map[string]any)
	c.mu.Unlock()

	var errs []error
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		if it.owned && it.close != nil {
			if err := it.close(ctx, it.value); err != nil {
				errs = append(errs, fmt.Errorf("closing service %q: %w", it.name, err))
			}
		}
	}
	return errors.Join(errs...)
}

// ModuleSpec defines a cohesive application module that contributes services, routes,
// middleware, operations, views, event subscriptions, and lifecycle hooks to an MVC App.
type ModuleSpec struct {
	Name      string
	DependsOn []string
	Register  func(app *App, c *Container) error
	Boot      func(ctx context.Context, app *App, c *Container) error
	OnStart   func(ctx context.Context, app *App) error
	OnStop    func(ctx context.Context, app *App) error
}

// ManagedResource represents a lifecycle-managed resource attached to an MVC App.
// If OwnedByFramework is true, MVC starts and closes the resource during Start/Shutdown
// and unwinds it on partial-startup failure. If OwnedByFramework is false (application-provided
// external resource), MVC may invoke Start if provided, but never closes the resource on
// Shutdown or startup unwind, leaving closure to the owning application.
type ManagedResource struct {
	Name             string
	OwnedByFramework bool
	Start            func(ctx context.Context) error
	Close            func(ctx context.Context) error
}

// StartOptions configures selective subsystem startup for App.StartWithOptions.
type StartOptions struct {
	Mode                 RunMode
	DisableMigrations    bool
	DisableQueueWorkers  bool
	DisableMailQueue     bool
	DisableServiceBroker bool
	DisableMonitor       bool
	DisableEventWorkers  bool
	DisableScheduler     bool
}

// StartupError reports a failure during App.StartWithOptions, including the failing
// step name and any errors encountered while unwinding already-started components.
type StartupError struct {
	Step       string
	Cause      error
	Unwound    []string
	UnwindErrs []error
}

func (e *StartupError) Error() string {
	if e == nil {
		return ""
	}
	if len(e.UnwindErrs) > 0 {
		return fmt.Sprintf("mvc: startup failed at step %q: %v (unwound=%v, unwind_errors=%v)",
			e.Step, e.Cause, e.Unwound, errors.Join(e.UnwindErrs...))
	}
	return fmt.Sprintf("mvc: startup failed at step %q: %v (unwound=%v)", e.Step, e.Cause, e.Unwound)
}

func (e *StartupError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

type appCompositionState struct {
	mu           sync.RWMutex
	state        LifecycleState
	container    *Container
	modules      map[string]ModuleSpec
	moduleOrder  []string
	resources    []ManagedResource
	activeUnwind []unwindEntry
	booted       bool
}

type unwindEntry struct {
	name  string
	close func(ctx context.Context) error
}

var appCompRegistry sync.Map // map[*App]*appCompositionState

func (app *App) compState() *appCompositionState {
	if existing, ok := appCompRegistry.Load(app); ok {
		return existing.(*appCompositionState)
	}
	st := &appCompositionState{
		state:     StateConstructed,
		container: NewContainer(),
		modules:   make(map[string]ModuleSpec),
	}
	actual, _ := appCompRegistry.LoadOrStore(app, st)
	return actual.(*appCompositionState)
}

// Container returns the explicit dependency-injection Container associated with app.
func (app *App) Container() *Container {
	return app.compState().container
}

// LifecycleState returns the current explicit LifecycleState of app.
func (app *App) LifecycleState() LifecycleState {
	cs := app.compState()
	cs.mu.RLock()
	st := cs.state
	cs.mu.RUnlock()

	app.lifecycleMu.Lock()
	started := app.started
	stopped := app.stopped
	app.lifecycleMu.Unlock()

	if stopped && st != StateStopping {
		return StateStopped
	}
	if started && st == StateConstructed {
		return StateReady
	}
	return st
}

// RegisterModule registers an application ModuleSpec on app. Registration runs the module's
// Register hook immediately against app and app.Container().
func (app *App) RegisterModule(mod ModuleSpec) error {
	name := strings.TrimSpace(mod.Name)
	if name == "" {
		return errors.New("mvc: module name must not be empty")
	}
	mod.Name = name

	cs := app.compState()
	cs.mu.Lock()
	if cs.state != StateConstructed {
		cs.mu.Unlock()
		return fmt.Errorf("%w: cannot register module %q in state %q", ErrInvalidLifecycleTransition, name, cs.state)
	}
	if _, exists := cs.modules[name]; exists {
		cs.mu.Unlock()
		return fmt.Errorf("%w: module %q", ErrDuplicateService, name)
	}
	cs.modules[name] = mod
	cs.moduleOrder = append(cs.moduleOrder, name)
	c := cs.container
	cs.mu.Unlock()

	if mod.Register != nil {
		if err := mod.Register(app, c); err != nil {
			cs.mu.Lock()
			delete(cs.modules, name)
			cs.moduleOrder = cs.moduleOrder[:len(cs.moduleOrder)-1]
			cs.mu.Unlock()
			return fmt.Errorf("mvc: module %q Register failed: %w", name, err)
		}
	}
	return nil
}

// RegisterResource attaches a ManagedResource to app with explicit framework vs. application ownership.
func (app *App) RegisterResource(res ManagedResource) error {
	name := strings.TrimSpace(res.Name)
	if name == "" {
		return errors.New("mvc: resource name must not be empty")
	}
	res.Name = name

	cs := app.compState()
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if cs.state != StateConstructed && cs.state != StateBooting {
		return fmt.Errorf("%w: cannot register resource %q in state %q", ErrInvalidLifecycleTransition, name, cs.state)
	}
	for _, r := range cs.resources {
		if r.Name == name {
			return fmt.Errorf("%w: resource %q", ErrDuplicateService, name)
		}
	}
	cs.resources = append(cs.resources, res)
	return nil
}

func (cs *appCompositionState) sortedModulesLocked() ([]ModuleSpec, error) {
	for _, name := range cs.moduleOrder {
		m := cs.modules[name]
		for _, dep := range m.DependsOn {
			dep = strings.TrimSpace(dep)
			if _, ok := cs.modules[dep]; !ok {
				return nil, fmt.Errorf("%w: module %q requires unregistered module %q", ErrMissingDependency, name, dep)
			}
		}
	}

	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)
	state := make(map[string]int, len(cs.moduleOrder))
	var path []string
	var out []ModuleSpec

	var dfs func(node string) error
	dfs = func(node string) error {
		state[node] = visiting
		path = append(path, node)
		m := cs.modules[node]
		for _, dep := range m.DependsOn {
			dep = strings.TrimSpace(dep)
			switch state[dep] {
			case visiting:
				idx := 0
				for i, p := range path {
					if p == dep {
						idx = i
						break
					}
				}
				chain := append(append([]string(nil), path[idx:]...), dep)
				return fmt.Errorf("%w: module cycle %s", ErrDependencyCycle, strings.Join(chain, " -> "))
			case unvisited:
				if err := dfs(dep); err != nil {
					return err
				}
			}
		}
		path = path[:len(path)-1]
		state[node] = visited
		out = append(out, m)
		return nil
	}

	for _, name := range cs.moduleOrder {
		if state[name] == unvisited {
			if err := dfs(name); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// StartWithOptions validates modules and container services, boots modules in topological
// order, starts only the subsystems enabled by opts, and automatically unwinds already-started
// resources in reverse order if any startup step fails.
func (app *App) StartWithOptions(ctx context.Context, opts StartOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.Mode == "" {
		opts.Mode = ModeFull
	}
	switch opts.Mode {
	case ModeCLI:
		opts.DisableQueueWorkers = true
		opts.DisableMailQueue = true
		opts.DisableServiceBroker = true
		opts.DisableMonitor = true
		opts.DisableEventWorkers = true
		opts.DisableScheduler = true
	case ModeHTTP:
		opts.DisableQueueWorkers = true
		opts.DisableScheduler = true
	}

	cs := app.compState()
	cs.mu.Lock()
	if cs.state == StateStopped || cs.state == StateStopping {
		cs.mu.Unlock()
		return fmt.Errorf("%w: cannot restart a stopped App instance", ErrInvalidLifecycleTransition)
	}
	if cs.state == StateReady {
		cs.mu.Unlock()
		return nil
	}
	cs.state = StateBooting
	sortedMods, err := cs.sortedModulesLocked()
	resources := append([]ManagedResource(nil), cs.resources...)
	c := cs.container
	alreadyBooted := cs.booted
	cs.mu.Unlock()

	if err != nil {
		cs.mu.Lock()
		cs.state = StateFailed
		cs.mu.Unlock()
		return err
	}

	// Validate and boot eager container services
	if err := c.BootEager(ctx); err != nil {
		cs.mu.Lock()
		cs.state = StateFailed
		cs.mu.Unlock()
		return err
	}

	if !alreadyBooted {
		for _, mod := range sortedMods {
			if mod.Boot != nil {
				if err := mod.Boot(ctx, app, c); err != nil {
					_ = c.Close(ctx)
					cs.mu.Lock()
					cs.state = StateFailed
					cs.mu.Unlock()
					return &StartupError{Step: "module.boot:" + mod.Name, Cause: err}
				}
			}
		}
		cs.mu.Lock()
		cs.booted = true
		cs.mu.Unlock()
	}

	app.lifecycleMu.Lock()
	if app.stopped {
		app.lifecycleMu.Unlock()
		return fmt.Errorf("%w: cannot restart a stopped App instance", ErrInvalidLifecycleTransition)
	}
	if app.started {
		app.lifecycleMu.Unlock()
		cs.mu.Lock()
		cs.state = StateReady
		cs.mu.Unlock()
		return nil
	}

	cs.mu.Lock()
	cs.state = StateStarting
	cs.activeUnwind = nil
	cs.mu.Unlock()

	var unwindStack []unwindEntry
	pushUnwind := func(name string, fn func(context.Context) error) {
		unwindStack = append(unwindStack, unwindEntry{name: name, close: fn})
	}
	unwindOnFailure := func(failedStep string, cause error) error {
		var unwound []string
		var unwindErrs []error
		for i := len(unwindStack) - 1; i >= 0; i-- {
			u := unwindStack[i]
			unwound = append(unwound, u.name)
			if u.close != nil {
				if uErr := u.close(ctx); uErr != nil {
					unwindErrs = append(unwindErrs, fmt.Errorf("%s: %w", u.name, uErr))
				}
			}
		}
		_ = c.Close(ctx)
		cs.mu.Lock()
		cs.state = StateFailed
		cs.activeUnwind = nil
		cs.mu.Unlock()
		app.lifecycleMu.Unlock()
		return &StartupError{
			Step:       failedStep,
			Cause:      cause,
			Unwound:    unwound,
			UnwindErrs: unwindErrs,
		}
	}

	// 1. Store migrations
	if !opts.DisableMigrations && app.Migrator != nil {
		if _, err := app.Migrator.Up(ctx); err != nil {
			return unwindOnFailure("store.migrations", err)
		}
	}

	// 2. MongoDB connection and migrations
	if app.mongoActive && app.MongoClient != nil {
		if err := app.MongoClient.Connect(ctx); err != nil {
			return unwindOnFailure("mongo.connect", err)
		}
		pushUnwind("mongo.connect", func(uCtx context.Context) error {
			return app.MongoClient.Close(uCtx)
		})
		if !opts.DisableMigrations && app.MongoMigrator != nil && app.mongoMigrationsCount > 0 {
			if _, err := app.MongoMigrator.Up(ctx); err != nil {
				return unwindOnFailure("mongo.migrations", err)
			}
		}
	}

	// 3. Redis pool connection
	if app.redisPoolActive && app.RedisPool != nil {
		if err := app.RedisPool.Connect(ctx); err != nil {
			return unwindOnFailure("redis.connect", err)
		}
		pushUnwind("redis.connect", func(_ context.Context) error {
			return app.RedisPool.Close()
		})
		if app.enableRedisCacheTier && app.Cache != nil {
			app.Cache.WithDistributedBackend(NewRedisCacheBackend(app.RedisPool))
		}
	}

	// 4. Managed resources (starts all, registers unwind only for OwnedByFramework == true)
	for _, res := range resources {
		r := res
		if r.Start != nil {
			if err := r.Start(ctx); err != nil {
				return unwindOnFailure("resource:"+r.Name, err)
			}
		}
		if r.OwnedByFramework && r.Close != nil {
			pushUnwind("resource:"+r.Name, r.Close)
		}
	}

	// 5. Background workers according to RunMode / StartOptions
	bgCtx, cancel := context.WithCancel(context.Background())
	app.bgCancel = cancel
	pushUnwind("bg.context", func(_ context.Context) error {
		cancel()
		return nil
	})

	if !opts.DisableEventWorkers {
		app.Events.StartAsyncWorkers(2, 128)
		pushUnwind("events.workers", func(uCtx context.Context) error {
			return app.Events.ShutdownAsyncWorkers(uCtx)
		})
	}
	if !opts.DisableQueueWorkers {
		workers, _ := app.Config.Int("QUEUE_WORKERS", 2)
		if workers > 0 {
			app.Queue.StartWorkers(bgCtx, workers)
			pushUnwind("queue.workers", func(uCtx context.Context) error {
				return app.Queue.Shutdown(uCtx)
			})
		}
	}
	if !opts.DisableMailQueue && app.MailQueue != nil {
		_, _ = app.MailQueue.Recover()
		app.MailQueue.Start(bgCtx)
		pushUnwind("mail.queue", func(uCtx context.Context) error {
			return app.MailQueue.Shutdown(uCtx)
		})
	}
	if !opts.DisableServiceBroker && app.ServiceBroker != nil {
		app.ServiceBroker.Start(bgCtx)
		pushUnwind("microservice.broker", func(uCtx context.Context) error {
			return app.ServiceBroker.Shutdown(uCtx)
		})
	}
	if !opts.DisableMonitor && app.Monitor != nil {
		if err := app.Monitor.Start(bgCtx); err != nil {
			return unwindOnFailure("monitor.start", err)
		}
		pushUnwind("monitor.start", func(uCtx context.Context) error {
			return app.Monitor.Shutdown(uCtx)
		})
	}
	if !opts.DisableScheduler {
		app.Scheduler.Start(bgCtx, 50*time.Millisecond)
		pushUnwind("scheduler.start", func(uCtx context.Context) error {
			return app.Scheduler.Shutdown(uCtx)
		})
	}
	if opts.Mode != ModeCLI && app.Reconcile != nil {
		_, _ = app.Reconcile.Recover(bgCtx)
		if err := app.Reconcile.Start(bgCtx); err != nil {
			return unwindOnFailure("reconcile.start", err)
		}
		pushUnwind("reconcile.start", func(uCtx context.Context) error {
			_, err := app.Reconcile.Shutdown(uCtx)
			return err
		})
	}

	// 6. Module OnStart hooks in topological order
	for _, mod := range sortedMods {
		m := mod
		if m.OnStart != nil {
			if err := m.OnStart(ctx, app); err != nil {
				return unwindOnFailure("module.start:"+m.Name, err)
			}
		}
		if m.OnStop != nil {
			pushUnwind("module.stop:"+m.Name, func(uCtx context.Context) error {
				return m.OnStop(uCtx, app)
			})
		}
	}

	app.started = true
	cs.mu.Lock()
	cs.state = StateReady
	cs.activeUnwind = unwindStack
	cs.mu.Unlock()
	app.lifecycleMu.Unlock()

	app.Logger.InfoContext(ctx, "mvc application started",
		slog.String("app", app.Config.String("APP_NAME", "")),
		slog.String("mode", string(opts.Mode)),
	)
	return nil
}

// ShutdownGraceful stops modules, framework-owned resources, and core MVC subsystems
// in reverse startup order while leaving application-owned external resources untouched.
func (app *App) ShutdownGraceful(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	cs := app.compState()
	cs.mu.Lock()
	if cs.state == StateStopped {
		cs.mu.Unlock()
		return nil
	}
	cs.state = StateStopping
	sortedMods, _ := cs.sortedModulesLocked()
	resources := append([]ManagedResource(nil), cs.resources...)
	c := cs.container
	cs.activeUnwind = nil
	cs.mu.Unlock()

	var errs []error
	// 1. Stop modules in reverse topological order
	for i := len(sortedMods) - 1; i >= 0; i-- {
		m := sortedMods[i]
		if m.OnStop != nil {
			if err := m.OnStop(ctx, app); err != nil {
				errs = append(errs, fmt.Errorf("module %q OnStop: %w", m.Name, err))
			}
		}
	}
	// 2. Close framework-owned resources in reverse registration order
	for i := len(resources) - 1; i >= 0; i-- {
		r := resources[i]
		if r.OwnedByFramework && r.Close != nil {
			if err := r.Close(ctx); err != nil {
				errs = append(errs, fmt.Errorf("resource %q Close: %w", r.Name, err))
			}
		}
	}
	// 3. Close framework-owned container singletons
	if err := c.Close(ctx); err != nil {
		errs = append(errs, err)
	}
	// 4. Shutdown core MVC subsystems
	if err := app.Shutdown(ctx); err != nil {
		errs = append(errs, err)
	}

	cs.mu.Lock()
	cs.state = StateStopped
	cs.mu.Unlock()
	return errors.Join(errs...)
}

// BackgroundContext derives a context for asynchronous or background work that preserves
// W3C TraceContext and authenticated Principal metadata from reqCtx without inheriting
// reqCtx's HTTP request cancellation. The returned context is canceled when app shuts down
// or when timeout elapses (if timeout > 0).
func (app *App) BackgroundContext(reqCtx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	base := context.Background()
	if reqCtx != nil {
		if tc, ok := observe.TraceContextFromContext(reqCtx); ok {
			base = observe.WithTraceContext(base, tc)
		}
		if p, ok := security.PrincipalFromContext(reqCtx); ok && p != nil {
			base = security.WithPrincipal(base, p)
		}
	}

	var ctx context.Context
	var cancel context.CancelFunc
	if timeout > 0 {
		ctx, cancel = context.WithTimeout(base, timeout)
	} else {
		ctx, cancel = context.WithCancel(base)
	}
	return ctx, cancel
}

// TrustBoundaryConfig configures HTTP trust boundaries, body limits, host allowlists,
// trusted reverse proxies, and browser Origin enforcement.
type TrustBoundaryConfig struct {
	// MaxBodyBytes limits request body size via http.MaxBytesReader (default 5 MiB).
	MaxBodyBytes int64
	// AllowedHosts restricts incoming Host headers to the configured hostnames (empty allows any).
	AllowedHosts []string
	// TrustedProxies lists proxy IP addresses allowed to supply X-Forwarded-For / X-Forwarded-Proto.
	TrustedProxies []string
	// EnforceBrowserOrigin verifies Origin / Sec-Fetch-Site headers on state-changing requests (POST/PUT/PATCH/DELETE).
	EnforceBrowserOrigin bool
}

type resolvedClientIPKey struct{}

// ResolvedClientIPFromContext returns the trust-boundary-verified client IP address for r.
func ResolvedClientIPFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(resolvedClientIPKey{}).(string)
	return v
}

// TrustBoundaryMiddleware enforces HTTP body size limits, Host header validation,
// trusted proxy X-Forwarded-For resolution, and browser Origin checks.
func (app *App) TrustBoundaryMiddleware(cfg TrustBoundaryConfig) func(http.Handler) http.Handler {
	maxBytes := cfg.MaxBodyBytes
	if maxBytes <= 0 {
		if v, err := app.Config.Int("MAX_UPLOAD_BYTES", 5*1024*1024); err == nil && v > 0 {
			maxBytes = int64(v)
		} else {
			maxBytes = 5 * 1024 * 1024
		}
	}
	allowedHosts := make(map[string]struct{}, len(cfg.AllowedHosts))
	for _, h := range cfg.AllowedHosts {
		h = strings.ToLower(strings.TrimSpace(h))
		if h != "" {
			allowedHosts[h] = struct{}{}
		}
	}
	trustedProxies := make(map[string]struct{}, len(cfg.TrustedProxies))
	for _, p := range cfg.TrustedProxies {
		p = strings.TrimSpace(p)
		if p != "" {
			trustedProxies[p] = struct{}{}
		}
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// 1. Validate Host header if AllowedHosts is configured
			if len(allowedHosts) > 0 {
				reqHost := strings.ToLower(strings.TrimSpace(r.Host))
				if h, _, err := net.SplitHostPort(reqHost); err == nil {
					reqHost = h
				}
				if _, ok := allowedHosts[reqHost]; !ok {
					http.Error(w, "400 Bad Request: untrusted Host header", http.StatusBadRequest)
					return
				}
			}

			// 2. Browser Origin / Sec-Fetch-Site check on state-changing methods
			if cfg.EnforceBrowserOrigin && isStateChangingMethod(r.Method) {
				if secFetch := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); secFetch == "cross-site" {
					http.Error(w, "403 Forbidden: cross-site request blocked", http.StatusForbidden)
					return
				}
				if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" && origin != "null" {
					u, err := url.Parse(origin)
					reqHost := strings.ToLower(strings.TrimSpace(r.Host))
					if err != nil || !strings.EqualFold(u.Host, reqHost) {
						if len(allowedHosts) == 0 {
							http.Error(w, "403 Forbidden: origin mismatch", http.StatusForbidden)
							return
						}
						originHost := strings.ToLower(u.Hostname())
						if _, ok := allowedHosts[originHost]; !ok {
							http.Error(w, "403 Forbidden: untrusted origin", http.StatusForbidden)
							return
						}
					}
				} else if origin == "null" {
					http.Error(w, "403 Forbidden: null origin rejected", http.StatusForbidden)
					return
				}
			}

			// 3. Trusted proxy client IP resolution (never trust X-Forwarded-For from untrusted peers)
			peerIP := strings.TrimSpace(r.RemoteAddr)
			if h, _, err := net.SplitHostPort(peerIP); err == nil {
				peerIP = h
			}
			clientIP := peerIP
			if _, trusted := trustedProxies[peerIP]; trusted {
				if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
					parts := strings.Split(xff, ",")
					if first := strings.TrimSpace(parts[0]); first != "" {
						clientIP = first
					}
				}
			} else {
				// Strip spoofed forwarding headers from untrusted direct peers
				r.Header.Del("X-Forwarded-For")
				r.Header.Del("X-Forwarded-Proto")
				r.Header.Del("X-Real-IP")
			}

			// 4. Enforce request body size limit
			if r.Body != nil && r.Body != http.NoBody {
				r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
			}

			ctx := context.WithValue(r.Context(), resolvedClientIPKey{}, clientIP)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func isStateChangingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

// BindAndValidateRequest decodes either a JSON object or an HTML form body within maxBytes
// into a normalized string map and runs a server-side validation callback using *validation.Validator.
func (app *App) BindAndValidateRequest(
	w http.ResponseWriter,
	r *http.Request,
	maxBytes int64,
	check func(v *validation.Validator, fields map[string]string),
) (map[string]string, validation.Errors, error) {
	if maxBytes <= 0 {
		maxBytes = 1024 * 1024
	}
	if r.Body != nil && r.Body != http.NoBody {
		r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	}

	fields := make(map[string]string)
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if strings.HasPrefix(ct, "application/json") {
		var raw map[string]any
		dec := json.NewDecoder(r.Body)
		if err := dec.Decode(&raw); err != nil && !errors.Is(err, io.EOF) {
			return nil, nil, err
		}
		for k, v := range raw {
			if v == nil {
				fields[k] = ""
			} else {
				fields[k] = fmt.Sprint(v)
			}
		}
	} else {
		if strings.HasPrefix(ct, "multipart/form-data") {
			if err := r.ParseMultipartForm(maxBytes); err != nil {
				return nil, nil, err
			}
		} else {
			if err := r.ParseForm(); err != nil {
				return nil, nil, err
			}
		}
		for k, vals := range r.Form {
			if len(vals) > 0 {
				fields[k] = vals[0]
			}
		}
	}

	v := validation.New()
	if check != nil {
		check(v, fields)
	}
	return fields, v.Errors(), nil
}

// WantsJSON reports whether r prefers an application/json response via Accept header or /api/ path.
func WantsJSON(r *http.Request) bool {
	if r == nil {
		return false
	}
	if strings.HasPrefix(r.URL.Path, "/api/") {
		return true
	}
	accept := strings.ToLower(r.Header.Get("Accept"))
	return strings.Contains(accept, "application/json")
}

// WriteProductionSafeError logs internalErr with trace context and writes a consistent
// JSON or HTML error response that hides internal details when APP_ENV is "production".
func (app *App) WriteProductionSafeError(
	w http.ResponseWriter,
	r *http.Request,
	status int,
	publicMessage string,
	internalErr error,
) {
	if status <= 0 {
		status = http.StatusInternalServerError
	}
	if strings.TrimSpace(publicMessage) == "" {
		publicMessage = http.StatusText(status)
	}
	var traceID string
	if r != nil {
		if tc, ok := observe.TraceContextFromContext(r.Context()); ok {
			traceID = tc.TraceID
		}
	}
	if internalErr != nil && app != nil && app.Logger != nil {
		ctx := context.Background()
		if r != nil {
			ctx = r.Context()
		}
		app.Logger.ErrorContext(ctx, "mvc request error",
			slog.Int("status", status),
			slog.String("trace_id", traceID),
			slog.String("error", internalErr.Error()),
		)
	}

	isProd := app != nil && app.Config != nil && app.Config.String("APP_ENV", "") == "production"
	detail := ""
	if !isProd && internalErr != nil {
		detail = internalErr.Error()
	}

	w.Header().Set("X-Content-Type-Options", "nosniff")
	if WantsJSON(r) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		payload := map[string]any{
			"error":   publicMessage,
			"status":  status,
			"traceId": traceID,
		}
		if detail != "" {
			payload["detail"] = detail
		}
		_ = json.NewEncoder(w).Encode(payload)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	escapedMsg := html.EscapeString(publicMessage)
	escapedTrace := html.EscapeString(traceID)
	_, _ = fmt.Fprintf(w, "<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>%d %s</title></head><body><main role=\"main\"><div role=\"alert\" aria-live=\"assertive\"><h1>%d %s</h1>",
		status, escapedMsg, status, escapedMsg)
	if detail != "" {
		_, _ = fmt.Fprintf(w, "<p>%s</p>", html.EscapeString(detail))
	}
	if escapedTrace != "" {
		_, _ = fmt.Fprintf(w, "<small>Trace ID: %s</small>", escapedTrace)
	}
	_, _ = io.WriteString(w, "</div></main></body></html>")
}
