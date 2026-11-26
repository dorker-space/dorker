package services

import (
	"context"
	"encoding/json"
	"fmt"
	"math"

	"dorker/internal/logger"
	"dorker/internal/models"

	"github.com/google/uuid"
)

// SystemOneQuestion represents one typed evaluation question sent to TypeSafe System One.
type SystemOneQuestion struct {
	Score  *SystemOneScoreQuestion
	Noul   *SystemOneNoulQuestion
	Choice *SystemOneChoiceQuestion
}

// SystemOneScoreQuestion grades state along an ordered rubric starting at index 0.
type SystemOneScoreQuestion struct {
	Instructions string
	Criteria     []string
}

// SystemOneNoulCriteria describes true and false outcomes for a Noul probability question.
type SystemOneNoulCriteria struct {
	True  string
	False string
}

// SystemOneNoulQuestion requests a calibrated true/false probability between 0 and 1.
type SystemOneNoulQuestion struct {
	Instructions string
	Criteria     *SystemOneNoulCriteria
}

// SystemOneChoiceQuestion selects one discrete label from Criteria.
type SystemOneChoiceQuestion struct {
	Instructions string
	Criteria     map[string]string
}

// SystemOneRequest carries the evaluation state, named questions, and optional HTTP headers.
type SystemOneRequest struct {
	State        string
	Questions    map[string]SystemOneQuestion
	ExtraHeaders map[string]string
}

// SystemOneAnswerType identifies the primitive returned in a SystemOneResponse entry.
type SystemOneAnswerType string

const (
	SystemOneAnswerScore  SystemOneAnswerType = "score"
	SystemOneAnswerNoul   SystemOneAnswerType = "noul"
	SystemOneAnswerChoice SystemOneAnswerType = "choice"
)

// SystemOneAnswer holds the decoded answer fields for one named System One question.
type SystemOneAnswer struct {
	Type        SystemOneAnswerType
	Score       float64
	LegendCount int
	Noul        float64
	Choice      string
}

// SystemOneResponse contains typed answers keyed by question ID and raw JSON debug bytes.
type SystemOneResponse struct {
	Answers  map[string]SystemOneAnswer
	RawDebug string
}

// TypeSafeClient invokes TypeSafe System One evaluations.
type TypeSafeClient interface {
	SystemOne(ctx context.Context, req SystemOneRequest) (*SystemOneResponse, error)
}

// JobClassifier scores and tiers a job posting against a candidate profile snapshot.
type JobClassifier interface {
	Classify(ctx context.Context, job models.Job, profile LegacyProfileSnapshot) (*models.MatchedJob, error)
}

const (
	jevLocationProhibitionThreshold = 0.60
	jevTechSuitableThreshold        = 0.75
	jevStratSuitableThreshold       = 0.75
	jevTechStretchMinThreshold      = 0.25
	jevBaselineThreshold            = 0.50

	jevLocationRejectionReason = "Location explicitly prohibited by requirements."
	jevBaselineRejectionReason = "Fails to meet baseline Level 2 (0.50) criteria."
)

// JobTierClassifier evaluates jobs via TypeSafe Jev and assigns suitability tiers.
type JobTierClassifier struct {
	client TypeSafeClient
	logger logger.Logger
}

// NewJobTierClassifier constructs a JobTierClassifier using the supplied TypeSafe client.
func NewJobTierClassifier(client TypeSafeClient, log logger.Logger) (*JobTierClassifier, error) {
	if client == nil {
		return nil, ErrNilTypeSafeClient
	}

	if log == nil {
		return nil, ErrNilLogger
	}

	return &JobTierClassifier{client: client, logger: log}, nil
}

// Classify scores a job against the legacy profile CV and preferences and assigns a tier.
func (c *JobTierClassifier) Classify(
	ctx context.Context, job models.Job, profile LegacyProfileSnapshot,
) (*models.MatchedJob, error) {
	if profile == nil {
		return nil, ErrNilProfileSnapshot
	}

	cv, err := profile.GetCV()
	if err != nil {
		return nil, fmt.Errorf("load profile cv: %w", err)
	}

	prefs, err := profile.GetPreferences()
	if err != nil {
		return nil, fmt.Errorf("load profile preferences: %w", err)
	}

	jobJSON, err := json.Marshal(job)
	if err != nil {
		return nil, fmt.Errorf("marshal job payload: %w", err)
	}

	fullState := cv.Text + "\n" + prefs.Text + "\n\n<job_payload>\n" + string(jobJSON) + "\n</job_payload>\n"

	resp, err := c.client.SystemOne(ctx, SystemOneRequest{
		State:     fullState,
		Questions: jobTierQuestions(),
	})
	if err != nil {
		c.logger.ErrorContext(ctx, "classify job failed", "job_id", job.ID, "error", err)

		return nil, err
	}

	return evaluateJobTier(job.ID, resp)
}

func jobTierQuestions() map[string]SystemOneQuestion {
	return map[string]SystemOneQuestion{
		"technical_capability_score": {
			Score: &SystemOneScoreQuestion{
				Instructions: `
                        How well candidate's profile aligns with the job in terms of technical capability of doing this jobs?
                        Estimate this considering next criteria:
                        - Does core stack aligns with candidate's main technologies: backend languages, cloud infra toolset?
                        - Is there any primary tool that candidate does not possess, and this would affect performance on the work?
                        - Verify if the title is not inflated. For example: title is inflated if it requires Senior engineer, 
                        however requirements and responsibilities describe an average Strong Junior/Middle role, 
                        so candidate might be suitable to it, even if he is not a Senior by only number of years of experience in profile.
                    `,
				Criteria: []string{
					"Unviable: Core stack mismatch or missing non-negotiable primary technologies.",
					"Poor: Significant technology gaps requiring substantial retraining.",
					"Moderate: Core concepts match, but missing secondary tools or requires slight ramp-up.",
					"Strong: Core stack matches almost completely, minor gaps only.",
					"Exceptional: Complete stack alignment, matches distributed systems and infra requirements directly.",
				},
			},
		},
		"strategic_value_score": {
			Score: &SystemOneScoreQuestion{
				Instructions: `
                        How well candidate's job preferences aligns with the job?
                        Estimate this considering next criteria:
                        - How comprehensively role satisfies candidates preferences?
                        - How high strategic value it gives to the candidate? Strategic value definition: 
                        how well candidate might improve his skills and expand his knowledge doing this job, 
                        and how much more competitive it would represent the candidate on the job market after resignation.
                    `,
				Criteria: []string{
					"Harmful: Severely underpaid, legacy monolithic stack, or low-code/no-code maintenance.",
					"Low: Standard monolithic web CRUD with minimal growth potential.",
					"Neutral: Acceptable compensation and standard backend development, but average technical upside.",
					"High: Solid compensation, modern backend/distributed systems work.",
					"Optimal: High compensation, deep focus on AI infrastructure, distributed systems, or custom protocol design.",
				},
			},
		},
		"location_prohibited": {
			Noul: &SystemOneNoulQuestion{
				Instructions: "Does this job posting contain explicit, non-negotiable legal restrictions that prevent hiring an independent contractor (ФОП) residing in Ukraine?",
				Criteria: &SystemOneNoulCriteria{
					True:  "ONLY IF the text explicitly states requirements such as: active government security clearance, mandatory US/EU citizenship or permanent residency, strict W-2 domestic payroll only, or explicit geographical bans.",
					False: "IF the text states 'Remote', mentions worldwide/EMEA hiring, or does not explicitly restrict residency.",
				},
			},
		},
	}
}

func evaluateJobTier(jobID string, resp *SystemOneResponse) (*models.MatchedJob, error) {
	if resp == nil {
		return nil, fmt.Errorf("system one returned nil response")
	}

	techScore, err := normalizeScoreAnswer(resp.Answers, "technical_capability_score")
	if err != nil {
		return nil, err
	}

	stratScore, err := normalizeScoreAnswer(resp.Answers, "strategic_value_score")
	if err != nil {
		return nil, err
	}

	locAns, ok := resp.Answers["location_prohibited"]
	if !ok || locAns.Type != SystemOneAnswerNoul {
		return nil, fmt.Errorf("missing or invalid location_prohibited noul answer")
	}

	matchID, err := uuid.NewV7()
	if err != nil {
		return nil, fmt.Errorf("generate match UUIDv7: %w", err)
	}

	var debug *string

	if resp.RawDebug != "" {
		raw := resp.RawDebug
		debug = &raw
	}

	matched := &models.MatchedJob{
		ID:                       matchID,
		JobID:                    jobID,
		TechnicalCapabilityScore: techScore,
		StrategicValueScore:      stratScore,
		PipelineStatus:           models.Pending,
		Debug:                    debug,
	}

	if locAns.Noul > jevLocationProhibitionThreshold {
		reason := jevLocationRejectionReason
		matched.SuitabilityTier = models.Rejected
		matched.RejectionReason = &reason

		return matched, nil
	}

	tier, reason := assignSuitabilityTier(techScore, stratScore)
	matched.SuitabilityTier = tier
	matched.RejectionReason = reason

	return matched, nil
}

func normalizeScoreAnswer(answers map[string]SystemOneAnswer, key string) (float64, error) {
	ans, ok := answers[key]
	if !ok || ans.Type != SystemOneAnswerScore || ans.LegendCount <= 1 {
		return 0, fmt.Errorf("missing or invalid %s score answer", key)
	}

	normalized := ans.Score / float64(ans.LegendCount-1)

	return math.Round(normalized*100) / 100, nil
}

func assignSuitabilityTier(techScore, stratScore float64) (models.SuitabilityTier, *string) {
	switch {
	case techScore >= jevTechSuitableThreshold && stratScore >= jevStratSuitableThreshold:
		return models.Suitable, nil
	case techScore > jevTechStretchMinThreshold && techScore < jevTechSuitableThreshold && stratScore >= jevStratSuitableThreshold:
		return models.Stretch, nil
	case techScore >= jevBaselineThreshold && stratScore >= jevBaselineThreshold:
		return models.Runway, nil
	default:
		reason := jevBaselineRejectionReason

		return models.Rejected, &reason
	}
}
