package clients

import "errors"

// Sentinel errors for external SDK client construction and validation.
var (
	ErrNilTypeSafeSDK             = errors.New("typesafe SDK client cannot be nil")
	ErrNilOpenAIClient            = errors.New("openai client cannot be nil")
	ErrEmptyPromptPath            = errors.New("prompt path cannot be empty")
	ErrEmptyModel                 = errors.New("model cannot be empty")
	ErrIncompleteOpenAIResponse   = errors.New("openai response did not complete")
	ErrMissingJobMatch            = errors.New("job must include match before application generation")
	ErrInvalidGenerationSelection = errors.New("application generation must request cover letter or questions")
)
