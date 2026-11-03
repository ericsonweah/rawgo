package rawmongo

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Helper constructors for index key elements.
func Asc(field string) E         { return E{Key: field, Value: int32(1)} }
func Desc(field string) E        { return E{Key: field, Value: int32(-1)} }
func TextKey(field string) E     { return E{Key: field, Value: "text"} }
func Geo2DSphereKey(field string) E { return E{Key: field, Value: "2dsphere"} }
func Geo2DKey(field string) E    { return E{Key: field, Value: "2d"} }
func HashedKey(field string) E   { return E{Key: field, Value: "hashed"} }

// IndexOptions configures an IndexModel.
type IndexOptions struct {
	Name                    string
	Unique                  bool
	Sparse                  bool
	ExpireAfterSeconds      *int32
	PartialFilterExpression any
	Collation               *Collation
	Weights                 D
	DefaultLanguage         string
	LanguageOverride        string
	Hidden                  bool
}

// SetExpireAfter sets ExpireAfterSeconds from a time.Duration for TTL indexes.
func (io *IndexOptions) SetExpireAfter(d time.Duration) *IndexOptions {
	sec := int32(d / time.Second)
	io.ExpireAfterSeconds = &sec
	return io
}

// IndexModel defines a single MongoDB index key specification and its options.
type IndexModel struct {
	Keys    D
	Options IndexOptions
}

// NewIndexModel constructs an IndexModel with the specified key elements.
func NewIndexModel(keys ...E) IndexModel {
	return IndexModel{Keys: D(keys)}
}

// WithName sets the explicit index name.
func (m IndexModel) WithName(name string) IndexModel {
	m.Options.Name = name
	return m
}

// WithUnique marks the index as unique.
func (m IndexModel) WithUnique(unique bool) IndexModel {
	m.Options.Unique = unique
	return m
}

// WithSparse marks the index as sparse.
func (m IndexModel) WithSparse(sparse bool) IndexModel {
	m.Options.Sparse = sparse
	return m
}

// WithTTL sets the TTL expiration duration on the index.
func (m IndexModel) WithTTL(d time.Duration) IndexModel {
	sec := int32(d / time.Second)
	m.Options.ExpireAfterSeconds = &sec
	return m
}

// WithPartialFilter sets a partialFilterExpression on the index.
func (m IndexModel) WithPartialFilter(filter any) IndexModel {
	m.Options.PartialFilterExpression = filter
	return m
}

// WithCollation sets the Collation on the index.
func (m IndexModel) WithCollation(coll *Collation) IndexModel {
	m.Options.Collation = coll
	return m
}

// WithWeights sets text search weights on a text index.
func (m IndexModel) WithWeights(weights D) IndexModel {
	m.Options.Weights = weights
	return m
}

// ResolvedName returns m.Options.Name if set, or generates the standard MongoDB index name (`k1_v1_k2_v2`).
func (m IndexModel) ResolvedName() string {
	if strings.TrimSpace(m.Options.Name) != "" {
		return strings.TrimSpace(m.Options.Name)
	}
	parts := make([]string, 0, len(m.Keys)*2)
	for _, elem := range m.Keys {
		parts = append(parts, elem.Key, fmt.Sprint(elem.Value))
	}
	return strings.Join(parts, "_")
}

// IndexSpecification describes an existing index returned by IndexView.List.
type IndexSpecification struct {
	Name                    string `bson:"name" json:"name"`
	Namespace               string `bson:"ns,omitempty" json:"ns,omitempty"`
	Keys                    D      `bson:"key" json:"key"`
	Unique                  bool   `bson:"unique,omitempty" json:"unique,omitempty"`
	Sparse                  bool   `bson:"sparse,omitempty" json:"sparse,omitempty"`
	ExpireAfterSeconds      *int32 `bson:"expireAfterSeconds,omitempty" json:"expire_after_seconds,omitempty"`
	PartialFilterExpression Raw    `bson:"partialFilterExpression,omitempty" json:"-"`
	Weights                 D      `bson:"weights,omitempty" json:"weights,omitempty"`
}

// IndexView provides index creation, inspection, dropping, and safe reconciliation for a Collection.
type IndexView struct {
	coll *Collection
}

// Indexes returns an IndexView for managing indexes on c.
func (c *Collection) Indexes() IndexView {
	return IndexView{coll: c}
}

// CreateOne creates a single index on the collection and returns its index name.
func (iv IndexView) CreateOne(ctx context.Context, model IndexModel) (string, error) {
	names, err := iv.CreateMany(ctx, []IndexModel{model})
	if err != nil {
		return "", err
	}
	if len(names) == 0 {
		return "", nil
	}
	return names[0], nil
}

// CreateMany creates multiple indexes on the collection and returns their names.
func (iv IndexView) CreateMany(ctx context.Context, models []IndexModel) ([]string, error) {
	if len(models) == 0 {
		return nil, nil
	}
	lim := iv.coll.db.client.opts.Limits
	reg := iv.coll.db.client.opts.Registry

	specs := make(A, len(models))
	names := make([]string, len(models))
	for i, m := range models {
		if len(m.Keys) == 0 {
			return nil, fmt.Errorf("rawmongo: index model %d has empty Keys", i)
		}
		name := m.ResolvedName()
		names[i] = name
		spec := D{
			{Key: "key", Value: m.Keys},
			{Key: "name", Value: name},
		}
		if m.Options.Unique {
			spec = append(spec, E{Key: "unique", Value: true})
		}
		if m.Options.Sparse {
			spec = append(spec, E{Key: "sparse", Value: true})
		}
		if m.Options.ExpireAfterSeconds != nil {
			spec = append(spec, E{Key: "expireAfterSeconds", Value: *m.Options.ExpireAfterSeconds})
		}
		if m.Options.PartialFilterExpression != nil {
			pfRaw, err := toBSONDoc(m.Options.PartialFilterExpression, lim, reg)
			if err != nil {
				return nil, err
			}
			spec = append(spec, E{Key: "partialFilterExpression", Value: pfRaw})
		}
		if m.Options.Collation != nil {
			spec = append(spec, E{Key: "collation", Value: m.Options.Collation})
		}
		if len(m.Options.Weights) > 0 {
			spec = append(spec, E{Key: "weights", Value: m.Options.Weights})
		}
		if m.Options.DefaultLanguage != "" {
			spec = append(spec, E{Key: "default_language", Value: m.Options.DefaultLanguage})
		}
		if m.Options.LanguageOverride != "" {
			spec = append(spec, E{Key: "language_override", Value: m.Options.LanguageOverride})
		}
		if m.Options.Hidden {
			spec = append(spec, E{Key: "hidden", Value: true})
		}
		specs[i] = spec
	}

	cmd := D{
		{Key: "createIndexes", Value: iv.coll.name},
		{Key: "indexes", Value: specs},
	}
	_, err := iv.coll.db.client.executeCommand(ctx, commandSpec{
		db:              iv.coll.db.name,
		cmd:             cmd,
		writable:        true,
		writeConcern:    iv.coll.writeConcern,
		hasWriteConcern: true,
	})
	if err != nil {
		return nil, err
	}
	return names, nil
}

// DropOne drops a single index by name.
func (iv IndexView) DropOne(ctx context.Context, name string) error {
	if name == "" || name == "*" {
		return fmt.Errorf("rawmongo: DropOne requires a specific index name (got %q)", name)
	}
	cmd := D{
		{Key: "dropIndexes", Value: iv.coll.name},
		{Key: "index", Value: name},
	}
	_, err := iv.coll.db.client.executeCommand(ctx, commandSpec{
		db:              iv.coll.db.name,
		cmd:             cmd,
		writable:        true,
		writeConcern:    iv.coll.writeConcern,
		hasWriteConcern: true,
	})
	return err
}

// DropAll drops all non-`_id_` indexes on the collection.
func (iv IndexView) DropAll(ctx context.Context) error {
	cmd := D{
		{Key: "dropIndexes", Value: iv.coll.name},
		{Key: "index", Value: "*"},
	}
	_, err := iv.coll.db.client.executeCommand(ctx, commandSpec{
		db:              iv.coll.db.name,
		cmd:             cmd,
		writable:        true,
		writeConcern:    iv.coll.writeConcern,
		hasWriteConcern: true,
	})
	return err
}

// List returns all existing IndexSpecifications on the collection.
func (iv IndexView) List(ctx context.Context) ([]IndexSpecification, error) {
	reply, err := iv.coll.db.client.executeCommand(ctx, commandSpec{
		db:          iv.coll.db.name,
		cmd:         D{{Key: "listIndexes", Value: iv.coll.name}},
		writable:    true,
		retryableRd: true,
	})
	if err != nil {
		var se *ServerError
		if errors.As(err, &se) && se.Code == 26 { // NamespaceNotFound
			return nil, nil
		}
		return nil, err
	}
	cur, err := newCursorFromReply(iv.coll.db.client, iv.coll.db.name, iv.coll.name, reply, 0, 0)
	if err != nil {
		return nil, err
	}
	var specs []IndexSpecification
	if err := cur.All(ctx, &specs); err != nil {
		return nil, err
	}
	return specs, nil
}

// ReconcileOptions controls how IndexView.Reconcile handles extra or conflicting indexes.
type ReconcileOptions struct {
	// DropExtra allows dropping existing non-_id_ indexes that are not in the desired list.
	// False by default to prevent accidental destructive index drops in production.
	DropExtra bool
	// RecreateConflicting allows dropping and recreating an index when its options (such as Unique,
	// Sparse, or ExpireAfterSeconds) differ from the existing index on the server.
	// False by default to prevent accidental index rebuilds.
	RecreateConflicting bool
}

// IndexReconcileReport summarizes the actions performed or detected by IndexView.Reconcile.
type IndexReconcileReport struct {
	Created        []string `json:"created"`
	Unchanged      []string `json:"unchanged"`
	Recreated      []string `json:"recreated"`
	Dropped        []string `json:"dropped"`
	PreservedExtra []string `json:"preserved_extra"`
	Conflicts      []string `json:"conflicts"`
}

// Reconcile safely synchronizes the collection's indexes with desired.
// By default (ReconcileOptions{DropExtra: false, RecreateConflicting: false}), it creates
// missing indexes, preserves extra indexes, and reports option conflicts without dropping indexes.
func (iv IndexView) Reconcile(ctx context.Context, desired []IndexModel, opts ...ReconcileOptions) (*IndexReconcileReport, error) {
	var ro ReconcileOptions
	if len(opts) > 0 {
		ro = opts[0]
	}

	existing, err := iv.List(ctx)
	if err != nil {
		return nil, err
	}

	byName := make(map[string]IndexSpecification, len(existing))
	byKeySig := make(map[string]IndexSpecification, len(existing))
	for _, ex := range existing {
		byName[ex.Name] = ex
		byKeySig[indexKeySignature(ex.Keys)] = ex
	}

	report := &IndexReconcileReport{}
	desiredNames := make(map[string]bool, len(desired))

	for _, m := range desired {
		name := m.ResolvedName()
		keySig := indexKeySignature(m.Keys)
		desiredNames[name] = true

		ex, found := byName[name]
		if !found {
			if exByKey, ok := byKeySig[keySig]; ok {
				ex = exByKey
				found = true
				desiredNames[ex.Name] = true
			}
		}

		if !found {
			createdName, err := iv.CreateOne(ctx, m)
			if err != nil {
				return report, err
			}
			report.Created = append(report.Created, createdName)
			continue
		}

		// Compare key signature and core options.
		if indexMatchesSpec(m, ex) {
			report.Unchanged = append(report.Unchanged, ex.Name)
			continue
		}

		if !ro.RecreateConflicting {
			report.Conflicts = append(report.Conflicts, ex.Name)
			continue
		}

		if err := iv.DropOne(ctx, ex.Name); err != nil {
			return report, err
		}
		createdName, err := iv.CreateOne(ctx, m)
		if err != nil {
			return report, err
		}
		report.Recreated = append(report.Recreated, createdName)
	}

	for _, ex := range existing {
		if ex.Name == "_id_" || desiredNames[ex.Name] {
			continue
		}
		if ro.DropExtra {
			if err := iv.DropOne(ctx, ex.Name); err != nil {
				return report, err
			}
			report.Dropped = append(report.Dropped, ex.Name)
		} else {
			report.PreservedExtra = append(report.PreservedExtra, ex.Name)
		}
	}

	if len(report.Conflicts) > 0 {
		return report, fmt.Errorf("%w: %s", ErrIndexConflict, strings.Join(report.Conflicts, ", "))
	}
	return report, nil
}

func indexKeySignature(keys D) string {
	var b strings.Builder
	for i, el := range keys {
		if i > 0 {
			b.WriteByte('|')
		}
		b.WriteString(el.Key)
		b.WriteByte(':')
		switch v := el.Value.(type) {
		case int, int32, int64, float64:
			n, _ := strconv.ParseFloat(fmt.Sprint(v), 64)
			b.WriteString(strconv.FormatInt(int64(n), 10))
		default:
			b.WriteString(fmt.Sprint(v))
		}
	}
	return b.String()
}

func indexMatchesSpec(desired IndexModel, existing IndexSpecification) bool {
	if indexKeySignature(desired.Keys) != indexKeySignature(existing.Keys) {
		return false
	}
	if desired.Options.Unique != existing.Unique {
		return false
	}
	if desired.Options.Sparse != existing.Sparse {
		return false
	}
	dTTL := int32(-1)
	if desired.Options.ExpireAfterSeconds != nil {
		dTTL = *desired.Options.ExpireAfterSeconds
	}
	eTTL := int32(-1)
	if existing.ExpireAfterSeconds != nil {
		eTTL = *existing.ExpireAfterSeconds
	}
	return dTTL == eTTL
}

// ValidationLevel controls how MongoDB applies schema validators to existing vs modified documents.
type ValidationLevel string

const (
	ValidationLevelStrict   ValidationLevel = "strict"
	ValidationLevelModerate ValidationLevel = "moderate"
	ValidationLevelOff      ValidationLevel = "off"
)

// ValidationAction controls whether invalid documents are rejected ("error") or logged ("warn").
type ValidationAction string

const (
	ValidationActionError ValidationAction = "error"
	ValidationActionWarn  ValidationAction = "warn"
)

// CreateCollectionOptions configures Database.CreateCollection.
type CreateCollectionOptions struct {
	Validator          any
	ValidationLevel    ValidationLevel
	ValidationAction   ValidationAction
	Capped             bool
	SizeInBytes        int64
	MaxDocuments       int64
	Collation          *Collation
	ExpireAfterSeconds *int64
}

// CreateCollection explicitly creates a collection with optional $jsonSchema validator or capped settings.
func (db *Database) CreateCollection(ctx context.Context, name string, opts ...CreateCollectionOptions) error {
	lim := db.client.opts.Limits
	reg := db.client.opts.Registry
	cmd := D{{Key: "create", Value: name}}
	if len(opts) > 0 {
		o := opts[0]
		if o.Validator != nil {
			vRaw, err := toBSONDoc(o.Validator, lim, reg)
			if err != nil {
				return err
			}
			cmd = append(cmd, E{Key: "validator", Value: vRaw})
		}
		if o.ValidationLevel != "" {
			cmd = append(cmd, E{Key: "validationLevel", Value: string(o.ValidationLevel)})
		}
		if o.ValidationAction != "" {
			cmd = append(cmd, E{Key: "validationAction", Value: string(o.ValidationAction)})
		}
		if o.Capped {
			cmd = append(cmd, E{Key: "capped", Value: true})
		}
		if o.SizeInBytes > 0 {
			cmd = append(cmd, E{Key: "size", Value: o.SizeInBytes})
		}
		if o.MaxDocuments > 0 {
			cmd = append(cmd, E{Key: "max", Value: o.MaxDocuments})
		}
		if o.Collation != nil {
			cmd = append(cmd, E{Key: "collation", Value: o.Collation})
		}
		if o.ExpireAfterSeconds != nil {
			cmd = append(cmd, E{Key: "expireAfterSeconds", Value: *o.ExpireAfterSeconds})
		}
	}
	_, err := db.client.executeCommand(ctx, commandSpec{
		db:              db.name,
		cmd:             cmd,
		writable:        true,
		writeConcern:    db.writeConcern,
		hasWriteConcern: true,
	})
	return err
}

// UpdateValidator updates a collection's validator, validationLevel, and validationAction via collMod.
func (db *Database) UpdateValidator(
	ctx context.Context,
	collName string,
	validator any,
	level ValidationLevel,
	action ValidationAction,
) error {
	lim := db.client.opts.Limits
	reg := db.client.opts.Registry
	vRaw, err := toBSONDoc(validator, lim, reg)
	if err != nil {
		return err
	}
	cmd := D{
		{Key: "collMod", Value: collName},
		{Key: "validator", Value: vRaw},
	}
	if level != "" {
		cmd = append(cmd, E{Key: "validationLevel", Value: string(level)})
	}
	if action != "" {
		cmd = append(cmd, E{Key: "validationAction", Value: string(action)})
	}
	_, err = db.client.executeCommand(ctx, commandSpec{
		db:              db.name,
		cmd:             cmd,
		writable:        true,
		writeConcern:    db.writeConcern,
		hasWriteConcern: true,
	})
	return err
}

// ListCollections returns specifications for all collections in db matching filter.
func (db *Database) ListCollections(ctx context.Context, filter any) ([]CollectionSpecification, error) {
	lim := db.client.opts.Limits
	reg := db.client.opts.Registry
	cmd := D{{Key: "listCollections", Value: int32(1)}}
	if filter != nil {
		fRaw, err := toBSONDoc(filter, lim, reg)
		if err != nil {
			return nil, err
		}
		cmd = append(cmd, E{Key: "filter", Value: fRaw})
	}
	reply, err := db.client.executeCommand(ctx, commandSpec{
		db:          db.name,
		cmd:         cmd,
		writable:    true,
		retryableRd: true,
	})
	if err != nil {
		return nil, err
	}
	cur, err := newCursorFromReply(db.client, db.name, "$cmd.listCollections", reply, 0, 0)
	if err != nil {
		return nil, err
	}
	var specs []CollectionSpecification
	if err := cur.All(ctx, &specs); err != nil {
		return nil, err
	}
	return specs, nil
}

// ListCollectionNames returns the names of all collections in db matching filter.
func (db *Database) ListCollectionNames(ctx context.Context, filter any) ([]string, error) {
	specs, err := db.ListCollections(ctx, filter)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(specs))
	for i, s := range specs {
		names[i] = s.Name
	}
	return names, nil
}

// JSONSchemaBuilder constructs MongoDB $jsonSchema collection validator documents.
type JSONSchemaBuilder struct {
	required             []string
	properties           D
	additionalProperties *bool
}

// NewJSONSchema creates a new JSONSchemaBuilder for an object document validator.
func NewJSONSchema() *JSONSchemaBuilder {
	return &JSONSchemaBuilder{}
}

// Required adds required field names to the schema.
func (b *JSONSchemaBuilder) Required(fields ...string) *JSONSchemaBuilder {
	for _, f := range fields {
		if f != "" && !slices.Contains(b.required, f) {
			b.required = append(b.required, f)
		}
	}
	return b
}

// AdditionalProperties configures whether fields not listed in Properties are permitted.
func (b *JSONSchemaBuilder) AdditionalProperties(allowed bool) *JSONSchemaBuilder {
	b.additionalProperties = &allowed
	return b
}

// Property defines the schema rule document for a field.
func (b *JSONSchemaBuilder) Property(field string, propSchema D) *JSONSchemaBuilder {
	b.properties.Set(field, propSchema)
	return b
}

// Build returns the complete `D{{"$jsonSchema", ...}}` validator document.
func (b *JSONSchemaBuilder) Build() D {
	schema := D{{Key: "bsonType", Value: "object"}}
	if len(b.required) > 0 {
		req := make(A, len(b.required))
		for i, r := range b.required {
			req[i] = r
		}
		schema = append(schema, E{Key: "required", Value: req})
	}
	if len(b.properties) > 0 {
		schema = append(schema, E{Key: "properties", Value: b.properties})
	}
	if b.additionalProperties != nil {
		schema = append(schema, E{Key: "additionalProperties", Value: *b.additionalProperties})
	}
	return D{{Key: "$jsonSchema", Value: schema}}
}

// Property schema helpers for JSONSchemaBuilder.
func SchemaString(minLen, maxLen int, pattern string) D {
	d := D{{Key: "bsonType", Value: "string"}}
	if minLen > 0 {
		d = append(d, E{Key: "minLength", Value: int32(minLen)})
	}
	if maxLen > 0 {
		d = append(d, E{Key: "maxLength", Value: int32(maxLen)})
	}
	if pattern != "" {
		d = append(d, E{Key: "pattern", Value: pattern})
	}
	return d
}

func SchemaEnum(bsonType string, values ...any) D {
	arr := make(A, len(values))
	copy(arr, values)
	d := D{}
	if bsonType != "" {
		d = append(d, E{Key: "bsonType", Value: bsonType})
	}
	d = append(d, E{Key: "enum", Value: arr})
	return d
}

func SchemaNumber(bsonType string, min, max *float64) D {
	if bsonType == "" {
		bsonType = "number"
	}
	d := D{{Key: "bsonType", Value: bsonType}}
	if min != nil {
		d = append(d, E{Key: "minimum", Value: *min})
	}
	if max != nil {
		d = append(d, E{Key: "maximum", Value: *max})
	}
	return d
}

// Migration represents a versioned, checksummed MongoDB database evolution step.
type Migration struct {
	Version  string
	Name     string
	Checksum string
	Up       func(ctx context.Context, db *Database) error
	Down     func(ctx context.Context, db *Database) error
}

func (m Migration) resolvedChecksum() string {
	if m.Checksum != "" {
		return m.Checksum
	}
	sum := sha256.Sum256([]byte(m.Version + ":" + m.Name))
	return hex.EncodeToString(sum[:])
}

// MigrationStatus reports the state of a registered migration.
type MigrationStatus struct {
	Version   string     `bson:"_id" json:"version"`
	Name      string     `bson:"name" json:"name"`
	Checksum  string     `bson:"checksum" json:"checksum"`
	Batch     int        `bson:"batch" json:"batch"`
	Applied   bool       `bson:"-" json:"applied"`
	AppliedAt *time.Time `bson:"applied_at,omitempty" json:"applied_at,omitempty"`
}

// Migrator coordinates controlled, repeatable, checksum-verified database migrations
// with distributed lock acquisition in MongoDB.
type Migrator struct {
	db             *Database
	historyColl    string
	lockColl       string
	lockTTL        time.Duration
	ownerID        string
	migrations     []Migration
}

// NewMigrator creates a new Migrator bound to db.
func NewMigrator(db *Database) *Migrator {
	oid := NewObjectID()
	return &Migrator{
		db:          db,
		historyColl: "_rawmongo_migrations",
		lockColl:    "_rawmongo_migration_locks",
		lockTTL:     2 * time.Minute,
		ownerID:     oid.Hex(),
	}
}

// Register adds one or more migrations to the Migrator.
func (m *Migrator) Register(migrations ...Migration) {
	m.migrations = append(m.migrations, migrations...)
	slices.SortFunc(m.migrations, func(a, b Migration) int {
		return strings.Compare(a.Version, b.Version)
	})
}

func (m *Migrator) acquireLock(ctx context.Context) error {
	now := time.Now().UTC()
	expires := now.Add(m.lockTTL)
	locks := m.db.Collection(m.lockColl)

	// Try to update expired lock or insert if not present.
	filter := D{
		{Key: "_id", Value: "migration_lock"},
		{Key: "$or", Value: A{
			D{{Key: "expires_at", Value: D{{Key: "$lte", Value: now}}}},
			D{{Key: "owner_id", Value: m.ownerID}},
		}},
	}
	update := D{
		{Key: "$set", Value: D{
			{Key: "owner_id", Value: m.ownerID},
			{Key: "acquired_at", Value: now},
			{Key: "expires_at", Value: expires},
		}},
	}
	_, err := locks.UpdateOne(ctx, filter, update, UpdateOptions{Upsert: true})
	if err != nil {
		if errors.Is(err, ErrDuplicateKeyWrite) {
			return ErrMigrationLockHeld
		}
		return err
	}
	return nil
}

func (m *Migrator) releaseLock(ctx context.Context) {
	locks := m.db.Collection(m.lockColl)
	_, _ = locks.DeleteOne(ctx, D{
		{Key: "_id", Value: "migration_lock"},
		{Key: "owner_id", Value: m.ownerID},
	})
}

// Up applies all pending migrations in ascending Version order after verifying checksums
// of already-applied migrations. Returns the number of newly applied migrations.
func (m *Migrator) Up(ctx context.Context) (int, error) {
	if err := m.acquireLock(ctx); err != nil {
		return 0, err
	}
	defer m.releaseLock(ctx)

	appliedMap, maxBatch, err := m.loadApplied(ctx)
	if err != nil {
		return 0, err
	}

	// Verify checksum integrity of all previously applied migrations.
	for _, mig := range m.migrations {
		if prev, ok := appliedMap[mig.Version]; ok {
			expected := mig.resolvedChecksum()
			if prev.Checksum != expected {
				return 0, fmt.Errorf("%w: version %s (%s) recorded=%s current=%s",
					ErrMigrationChecksumMismatch, mig.Version, mig.Name, prev.Checksum, expected)
			}
		}
	}

	nextBatch := maxBatch + 1
	appliedCount := 0
	hist := m.db.Collection(m.historyColl)

	for _, mig := range m.migrations {
		if _, already := appliedMap[mig.Version]; already {
			continue
		}
		if mig.Up != nil {
			if err := mig.Up(ctx, m.db); err != nil {
				return appliedCount, fmt.Errorf("rawmongo: migration %s (%s) Up failed: %w", mig.Version, mig.Name, err)
			}
		}
		now := time.Now().UTC()
		rec := MigrationStatus{
			Version:   mig.Version,
			Name:      mig.Name,
			Checksum:  mig.resolvedChecksum(),
			Batch:     nextBatch,
			AppliedAt: &now,
		}
		if _, err := hist.InsertOne(ctx, rec); err != nil {
			return appliedCount, err
		}
		appliedCount++
	}
	return appliedCount, nil
}

// Down rolls back up to steps applied migrations in reverse Version order.
// If steps <= 0, rolls back 1 migration.
func (m *Migrator) Down(ctx context.Context, steps int) (int, error) {
	if steps <= 0 {
		steps = 1
	}
	if err := m.acquireLock(ctx); err != nil {
		return 0, err
	}
	defer m.releaseLock(ctx)

	appliedMap, _, err := m.loadApplied(ctx)
	if err != nil {
		return 0, err
	}

	hist := m.db.Collection(m.historyColl)
	rolledBack := 0
	for i := len(m.migrations) - 1; i >= 0 && rolledBack < steps; i-- {
		mig := m.migrations[i]
		if _, ok := appliedMap[mig.Version]; !ok {
			continue
		}
		if mig.Down == nil {
			return rolledBack, fmt.Errorf("rawmongo: migration %s (%s) has no Down function", mig.Version, mig.Name)
		}
		if err := mig.Down(ctx, m.db); err != nil {
			return rolledBack, fmt.Errorf("rawmongo: migration %s (%s) Down failed: %w", mig.Version, mig.Name, err)
		}
		if _, err := hist.DeleteOne(ctx, D{{Key: "_id", Value: mig.Version}}); err != nil {
			return rolledBack, err
		}
		rolledBack++
	}
	return rolledBack, nil
}

// Status returns the ordered list of all registered migrations and their applied state.
func (m *Migrator) Status(ctx context.Context) ([]MigrationStatus, error) {
	appliedMap, _, err := m.loadApplied(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]MigrationStatus, len(m.migrations))
	for i, mig := range m.migrations {
		if ap, ok := appliedMap[mig.Version]; ok {
			ap.Applied = true
			out[i] = ap
		} else {
			out[i] = MigrationStatus{
				Version:  mig.Version,
				Name:     mig.Name,
				Checksum: mig.resolvedChecksum(),
				Applied:  false,
			}
		}
	}
	return out, nil
}

func (m *Migrator) loadApplied(ctx context.Context) (map[string]MigrationStatus, int, error) {
	hist := m.db.Collection(m.historyColl)
	cur, err := hist.Find(ctx, D{}, FindOptions{Sort: D{{Key: "_id", Value: int32(1)}}})
	if err != nil {
		return nil, 0, err
	}
	var records []MigrationStatus
	if err := cur.All(ctx, &records); err != nil {
		return nil, 0, err
	}
	byVer := make(map[string]MigrationStatus, len(records))
	maxBatch := 0
	for _, r := range records {
		r.Applied = true
		byVer[r.Version] = r
		if r.Batch > maxBatch {
			maxBatch = r.Batch
		}
	}
	return byVer, maxBatch, nil
}
