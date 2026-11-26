package services

import (
	"context"
	"fmt"
	"strings"

	"dorker/internal/logger"
	"dorker/internal/models"
)

const defaultRejectBlockThreshold = 0.65

// ProfileMaterialClassifier selects relevant candidate materials for an application or discussion.
type ProfileMaterialClassifier interface {
	Classify(ctx context.Context, job models.Job, profile LegacyProfileSnapshot) (*models.ApplicationPacket, error)
}

// ProfileClassifierOption configures optional behavior on ProfileClassifier.
type ProfileClassifierOption func(*ProfileClassifier) error

// WithRejectBlockThreshold overrides the minimum Noul probability required to retain a block.
func WithRejectBlockThreshold(threshold float64) ProfileClassifierOption {
	return func(c *ProfileClassifier) error {
		if threshold < 0 || threshold > 1 {
			return ErrInvalidThreshold
		}

		c.rejectBlockThreshold = threshold

		return nil
	}
}

// ProfileClassifier evaluates candidate profile blocks against a job description via TypeSafe Jev.
type ProfileClassifier struct {
	client               TypeSafeClient
	logger               logger.Logger
	rejectBlockThreshold float64
}

// NewProfileClassifier constructs a ProfileClassifier with optional threshold configuration.
func NewProfileClassifier(client TypeSafeClient, log logger.Logger, opts ...ProfileClassifierOption) (*ProfileClassifier, error) {
	if client == nil {
		return nil, ErrNilTypeSafeClient
	}

	if log == nil {
		return nil, ErrNilLogger
	}

	clf := &ProfileClassifier{
		client:               client,
		logger:               log,
		rejectBlockThreshold: defaultRejectBlockThreshold,
	}

	for _, opt := range opts {
		if opt == nil {
			continue
		}

		if err := opt(clf); err != nil {
			return nil, err
		}
	}

	return clf, nil
}

// Classify scores candidate material blocks against job.Description and returns an unpersisted ApplicationPacket.
func (c *ProfileClassifier) Classify(
	ctx context.Context, job models.Job, profile LegacyProfileSnapshot,
) (*models.ApplicationPacket, error) {
	if job.Match == nil {
		return nil, ErrJobMissingMatch
	}

	if profile == nil {
		return nil, ErrNilProfileSnapshot
	}

	fullState := profile.FullDump() + "\n\n<job_payload>\n" + job.Description + "\n</job_payload>\n"
	materials, questions := buildProfileQuestions(profile)

	resp, err := c.client.SystemOne(ctx, SystemOneRequest{
		State:     fullState,
		Questions: questions,
		ExtraHeaders: map[string]string{
			"TypeSafe-Danger-Zone-Long-Context": "true",
		},
	})
	if err != nil {
		c.logger.ErrorContext(ctx, "classify profile materials failed", "job_id", job.ID, "error", err)

		return nil, err
	}

	return c.selectMaterials(job, materials, resp)
}

func buildProfileQuestions(profile LegacyProfileSnapshot) ([]models.Material, map[string]SystemOneQuestion) {
	materials := make([]models.Material, 0)
	questions := make(map[string]SystemOneQuestion)

	appendTransferableQuestions(&materials, questions, profile.GetExperience())
	appendTransferableQuestions(&materials, questions, profile.GetProjects())
	appendCoverLetterQuestion(&materials, questions, profile.GetCoverLetterExamples())
	appendPromptQuestions(&materials, questions, profile.GetDossier(),
		"How relevant answer to the question from Canonical written interview by the path %s inside xml profile would be suitable for this job?",
	)
	appendPromptQuestions(&materials, questions, profile.GetCoursework(),
		"How relevant this course by the path %s inside xml profile would be suitable for this job?",
	)

	return materials, questions
}

func appendTransferableQuestions(
	materials *[]models.Material, questions map[string]SystemOneQuestion, blocks []models.Material,
) {
	generalCriteria := &SystemOneNoulCriteria{
		True: "The block explicitly mentions a transferable technical skill, tool, or action required by the job " +
			"(e.g., conducting code reviews, writing automated tests, debugging, or using a specific language like Python/Go), " +
			"even if the overarching job title or project domain seems unrelated.",
		False: "The block contains zero overlapping technical skills or responsibilities with the target job.",
	}

	for _, material := range blocks {
		*materials = append(*materials, material)
		questions[material.ID] = SystemOneQuestion{
			Noul: &SystemOneNoulQuestion{
				Instructions: fmt.Sprintf(
					"Evaluate the candidate's historical experience block at XML path '%s'. "+
						"Does this block demonstrate ANY transferable skills (e.g., code reviewing, specific testing frameworks, Python/Go programming, or debugging) "+
						"that directly fulfill a requirement in the Target Job Description? "+
						"Do not evaluate the relevance of the candidate's historical job title or project name. "+
						"Focus exclusively on whether the technical actions, tools, and responsibilities executed in this specific block match the target job's requirements.",
					material.ID,
				),
				Criteria: generalCriteria,
			},
		}
	}
}

func appendCoverLetterQuestion(
	materials *[]models.Material, questions map[string]SystemOneQuestion, letters []models.Material,
) {
	if len(letters) == 0 {
		return
	}

	letterCriteria := make(map[string]string, len(letters))
	for _, material := range letters {
		*materials = append(*materials, material)
		letterCriteria[material.ID] = fmt.Sprintf(
			"Select this option if the cover letter located at XML path '%s' is the most suitable match for the job description.",
			material.ID,
		)
	}

	questions["cover_letter_selection"] = SystemOneQuestion{
		Choice: &SystemOneChoiceQuestion{
			Instructions: "Evaluate the provided cover letters in the XML profile. Which specific cover letter path represents the best foundational match for this job description's technical and cultural requirements?",
			Criteria:     letterCriteria,
		},
	}
}

func appendPromptQuestions(
	materials *[]models.Material, questions map[string]SystemOneQuestion, blocks []models.Material, format string,
) {
	for _, material := range blocks {
		*materials = append(*materials, material)
		questions[material.ID] = SystemOneQuestion{
			Noul: &SystemOneNoulQuestion{
				Instructions: fmt.Sprintf(format, material.ID),
			},
		}
	}
}

func (c *ProfileClassifier) selectMaterials(
	job models.Job, materials []models.Material, resp *SystemOneResponse,
) (*models.ApplicationPacket, error) {
	if resp == nil {
		return nil, fmt.Errorf("system one returned nil response")
	}

	lookup := make(map[string]models.Material, len(materials))
	for _, material := range materials {
		lookup[material.ID] = material
	}

	approved := make([]models.Material, 0)
	selectedIDs := make(map[string]bool)

	if choiceAns, ok := resp.Answers["cover_letter_selection"]; ok && choiceAns.Type == SystemOneAnswerChoice {
		if material, exists := lookup[choiceAns.Choice]; exists && !selectedIDs[material.ID] {
			selectedIDs[material.ID] = true
			approved = append(approved, material)
		}
	}

	// Preserve deterministic material discovery order across candidate blocks.
	for _, material := range materials {
		ans, ok := resp.Answers[material.ID]
		if !ok || ans.Type != SystemOneAnswerNoul {
			continue
		}

		if ans.Noul >= c.rejectBlockThreshold || strings.Contains(material.ID, "project.dorker") {
			if !selectedIDs[material.ID] {
				selectedIDs[material.ID] = true
				approved = append(approved, material)
			}
		}
	}

	var debug *string

	if resp.RawDebug != "" {
		raw := resp.RawDebug
		debug = &raw
	}

	return &models.ApplicationPacket{
		JobID:     job.ID,
		MatchID:   job.Match.ID,
		Questions: []models.Question{},
		Materials: approved,
		Debug:     debug,
	}, nil
}
