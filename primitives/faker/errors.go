package faker

import "errors"

// Sentinel errors returned by rawgo-faker.
var (
	// ErrInvalidConfig indicates a nil generator callback, nil writer, or invalid configuration parameter.
	ErrInvalidConfig = errors.New("faker: invalid configuration or nil callback/writer")

	// ErrInvalidRange indicates a numeric, temporal, or length range has min > max or invalid bounds.
	ErrInvalidRange = errors.New("faker: invalid min/max range or negative count")

	// ErrEmptySlice indicates an operation required a non-empty slice of choices.
	ErrEmptySlice = errors.New("faker: cannot select from an empty slice")

	// ErrInvalidWeight indicates weighted choices have negative or zero total weight.
	ErrInvalidWeight = errors.New("faker: invalid or non-positive choice weights")

	// ErrInvalidProbability indicates a probability parameter is outside [0.0, 1.0] or NaN.
	ErrInvalidProbability = errors.New("faker: probability must be within [0.0, 1.0]")

	// ErrUniquenessExhausted indicates a unique value could not be generated within MaxUniqueAttempts.
	ErrUniquenessExhausted = errors.New("faker: uniqueness constraint exhausted maximum retry attempts")

	// ErrBatchLimitExceeded indicates a requested batch or stream count exceeds the configured MaxBatchSize.
	ErrBatchLimitExceeded = errors.New("faker: requested batch count exceeds configured MaxBatchSize")

	// ErrInvalidTarget indicates Populate was called with a value that is not a non-nil pointer to a struct.
	ErrInvalidTarget = errors.New("faker: Populate target must be a non-nil pointer to a struct")

	// ErrUnsupportedTag indicates a struct field has a malformed or unknown faker struct tag.
	ErrUnsupportedTag = errors.New("faker: unsupported or malformed struct tag")

	// ErrUnknownProvider indicates a named custom provider has not been registered.
	ErrUnknownProvider = errors.New("faker: unknown custom provider")

	// ErrInvalidFactory indicates NewFactory was called with a nil Faker or nil BuilderFunc.
	ErrInvalidFactory = errors.New("faker: factory requires non-nil Faker and BuilderFunc")

	// ErrUnknownTrait indicates a named trait was requested on a Factory where it has not been registered.
	ErrUnknownTrait = errors.New("faker: unknown factory trait")

	// ErrInvalidLocale indicates a locale catalog is missing required entries.
	ErrInvalidLocale = errors.New("faker: invalid or incomplete locale catalog")

	// ErrDatasetIntegrity indicates a relational dataset failed foreign-key or financial invariant checks.
	ErrDatasetIntegrity = errors.New("faker: relational dataset referential or financial integrity check failed")
)
