package repositories

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"dorker/internal/logger"
	"dorker/internal/models"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
)

var (
	ErrProfileNotFound         = errors.New("profile not found")
	ErrInvalidProfile          = errors.New("invalid profile")
	ErrProfileEvidenceNotFound = errors.New("one or more attached evidence files were not found")
)

type ProfileRepository struct {
	db     *sqlx.DB
	logger logger.Logger
}

func NewProfileRepository(db *sqlx.DB, cfg *Config, log logger.Logger) (*ProfileRepository, error) {
	if db == nil {
		return nil, ErrNilDB
	}

	if cfg == nil {
		return nil, ErrNilConfig
	}

	if log == nil {
		return nil, ErrNilLogger
	}

	return &ProfileRepository{db: db, logger: log}, nil
}

type profileRow struct {
	ID                       int            `db:"id"`
	CreatedAt                time.Time      `db:"created_at"`
	UpdatedAt                time.Time      `db:"updated_at"`
	Name                     *string        `db:"name"`
	ProfileLinks             []byte         `db:"profile_links"`
	FirstName                *string        `db:"first_name"`
	LastName                 *string        `db:"last_name"`
	PreferredName            *string        `db:"preferred_name"`
	Email                    *string        `db:"email"`
	Phone                    *string        `db:"phone"`
	ResidenceCountry         *string        `db:"residence_country"`
	ResidenceRegion          *string        `db:"residence_region"`
	ResidenceCity            *string        `db:"residence_city"`
	Timezone                 *string        `db:"timezone"`
	LinkedinURL              *string        `db:"linkedin_url"`
	GithubURL                *string        `db:"github_url"`
	PortfolioURL             *string        `db:"portfolio_url"`
	DesiredRoleTitles        pq.StringArray `db:"desired_role_titles"`
	EmploymentTypes          pq.StringArray `db:"employment_types"`
	WorkArrangements         pq.StringArray `db:"work_arrangements"`
	PreferredWorkLocations   pq.StringArray `db:"preferred_work_locations"`
	WillingToRelocate        *bool          `db:"willing_to_relocate"`
	RelocationDestinations   pq.StringArray `db:"relocation_destinations"`
	WillingToTravel          *bool          `db:"willing_to_travel"`
	NoticePeriodDays         *int           `db:"notice_period_days"`
	Availability             *string        `db:"availability"`
	EarliestStartDate        *time.Time     `db:"earliest_start_date"`
	ProfessionalHeadline     *string        `db:"professional_headline"`
	ProfessionalSummary      *string        `db:"professional_summary"`
	Skills                   pq.StringArray `db:"skills"`
	EmploymentHistory        []byte         `db:"employment_history"`
	Education                []byte         `db:"education"`
	Languages                []byte         `db:"languages"`
	WorkAuthorizations       []byte         `db:"work_authorizations"`
	CompensationExpectations []byte         `db:"compensation_expectations"`
	Resumes                  []byte         `db:"resumes"`
	DefaultResumeID          *uuid.UUID     `db:"default_resume_id"`
}

func (row profileRow) ToDomain() (models.UserProfile, error) {
	profile := models.UserProfile{
		ID: row.ID, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
		ProfileDetails: models.ProfileDetails{
			Name: row.Name, FirstName: row.FirstName, LastName: row.LastName,
			PreferredName: row.PreferredName, Email: row.Email, Phone: row.Phone,
			ResidenceCountry: row.ResidenceCountry, ResidenceRegion: row.ResidenceRegion,
			ResidenceCity: row.ResidenceCity, Timezone: row.Timezone,
			LinkedinURL: row.LinkedinURL, GithubURL: row.GithubURL, PortfolioURL: row.PortfolioURL,
			DesiredRoleTitles:      []string(row.DesiredRoleTitles),
			PreferredWorkLocations: []string(row.PreferredWorkLocations),
			WillingToRelocate:      row.WillingToRelocate, RelocationDestinations: []string(row.RelocationDestinations),
			WillingToTravel: row.WillingToTravel, NoticePeriodDays: row.NoticePeriodDays,
			ProfessionalHeadline: row.ProfessionalHeadline, ProfessionalSummary: row.ProfessionalSummary,
			Skills: []string(row.Skills), DefaultResumeID: row.DefaultResumeID,
		},
	}
	for _, value := range row.EmploymentTypes {
		profile.EmploymentTypes = append(profile.EmploymentTypes, models.ProfileEmploymentType(value))
	}

	for _, value := range row.WorkArrangements {
		profile.WorkArrangements = append(profile.WorkArrangements, models.WorkArrangement(value))
	}

	if row.Availability != nil {
		value := models.Availability(*row.Availability)
		profile.Availability = &value
	}

	if row.EarliestStartDate != nil {
		value := row.EarliestStartDate.Format(time.DateOnly)
		profile.EarliestStartDate = &value
	}

	if err := decodeProfileJSON(&profile, row); err != nil {
		return models.UserProfile{}, err
	}

	if err := normalizeProfile(&profile.ProfileDetails); err != nil {
		return models.UserProfile{}, err
	}

	return profile, nil
}

func decodeProfileJSON(profile *models.UserProfile, row profileRow) error {
	jsonFields := []struct {
		name  string
		data  []byte
		value any
	}{
		{"profile_links", row.ProfileLinks, &profile.ProfileLinks},
		{"employment_history", row.EmploymentHistory, &profile.EmploymentHistory},
		{"education", row.Education, &profile.Education},
		{"languages", row.Languages, &profile.Languages},
		{"work_authorizations", row.WorkAuthorizations, &profile.WorkAuthorizations},
		{"compensation_expectations", row.CompensationExpectations, &profile.CompensationExpectations},
		{"resumes", row.Resumes, &profile.Resumes},
	}
	for _, field := range jsonFields {
		if len(field.data) == 0 || bytes.Equal(bytes.TrimSpace(field.data), []byte("null")) {
			return profileInvalid(field.name + " must be a non-null JSON array")
		}

		decoder := json.NewDecoder(bytes.NewReader(field.data))
		decoder.DisallowUnknownFields()

		if err := decoder.Decode(field.value); err != nil {
			return fmt.Errorf("decode profile %s: %w", field.name, err)
		}
	}

	return nil
}

func profileRowFromDomain(profile models.UserProfile) (profileRow, error) {
	row := profileRow{
		ID: profile.ID, CreatedAt: profile.CreatedAt, UpdatedAt: profile.UpdatedAt,
		Name: profile.Name, FirstName: profile.FirstName, LastName: profile.LastName,
		PreferredName: profile.PreferredName, Email: profile.Email, Phone: profile.Phone,
		ResidenceCountry: profile.ResidenceCountry, ResidenceRegion: profile.ResidenceRegion,
		ResidenceCity: profile.ResidenceCity, Timezone: profile.Timezone,
		LinkedinURL: profile.LinkedinURL, GithubURL: profile.GithubURL, PortfolioURL: profile.PortfolioURL,
		DesiredRoleTitles:      pq.StringArray(profile.DesiredRoleTitles),
		PreferredWorkLocations: pq.StringArray(profile.PreferredWorkLocations),
		WillingToRelocate:      profile.WillingToRelocate, RelocationDestinations: pq.StringArray(profile.RelocationDestinations),
		WillingToTravel: profile.WillingToTravel, NoticePeriodDays: profile.NoticePeriodDays,
		ProfessionalHeadline: profile.ProfessionalHeadline, ProfessionalSummary: profile.ProfessionalSummary,
		Skills: pq.StringArray(profile.Skills), DefaultResumeID: profile.DefaultResumeID,
	}
	for _, value := range profile.EmploymentTypes {
		row.EmploymentTypes = append(row.EmploymentTypes, string(value))
	}

	for _, value := range profile.WorkArrangements {
		row.WorkArrangements = append(row.WorkArrangements, string(value))
	}

	row.EmploymentTypes = nonNilProfileSlice(row.EmploymentTypes)
	row.WorkArrangements = nonNilProfileSlice(row.WorkArrangements)

	if profile.Availability != nil {
		value := string(*profile.Availability)
		row.Availability = &value
	}

	if profile.EarliestStartDate != nil {
		value, err := time.Parse(time.DateOnly, *profile.EarliestStartDate)
		if err != nil {
			return profileRow{}, fmt.Errorf("%w: earliest_start_date: %w", ErrInvalidProfile, err)
		}

		row.EarliestStartDate = &value
	}

	if err := encodeProfileJSON(profile, &row); err != nil {
		return profileRow{}, err
	}

	return row, nil
}

func encodeProfileJSON(profile models.UserProfile, row *profileRow) error {
	jsonFields := []struct {
		name  string
		value any
		data  *[]byte
	}{
		{"profile_links", profile.ProfileLinks, &row.ProfileLinks},
		{"employment_history", profile.EmploymentHistory, &row.EmploymentHistory},
		{"education", profile.Education, &row.Education},
		{"languages", profile.Languages, &row.Languages},
		{"work_authorizations", profile.WorkAuthorizations, &row.WorkAuthorizations},
		{"compensation_expectations", profile.CompensationExpectations, &row.CompensationExpectations},
		{"resumes", profile.Resumes, &row.Resumes},
	}
	for _, field := range jsonFields {
		data, err := json.Marshal(field.value)
		if err != nil {
			return fmt.Errorf("encode profile %s: %w", field.name, err)
		}

		*field.data = data
	}

	return nil
}

const getProfileQuery = `
	SELECT
		id,
		created_at,
		updated_at,
		name,
		profile_links,
		first_name,
		last_name,
		preferred_name,
		email,
		phone,
		residence_country,
		residence_region,
		residence_city,
		timezone,
		linkedin_url,
		github_url,
		portfolio_url,
		desired_role_titles,
		employment_types,
		work_arrangements,
		preferred_work_locations,
		willing_to_relocate,
		relocation_destinations,
		willing_to_travel,
		notice_period_days,
		availability,
		earliest_start_date,
		professional_headline,
		professional_summary,
		skills,
		employment_history,
		education,
		languages,
		work_authorizations,
		compensation_expectations,
		resumes,
		default_resume_id
	FROM users
	WHERE id = $1
`

// GetProfile intentionally creates and locks the owner row, matching profile
// mutation serialization rather than using a read-only transaction.
func (r *ProfileRepository) GetProfile(ctx context.Context, userID int) (*models.UserProfile, error) {
	var result models.UserProfile

	err := withOwnerTransaction(ctx, r.db, userID, func(tx *sqlx.Tx) error {
		var row profileRow
		if err := tx.GetContext(ctx, &row, getProfileQuery, userID); err != nil {
			return profileReadError(err)
		}

		profile, err := row.ToDomain()
		if err != nil {
			return err
		}

		result = profile

		return nil
	})
	if err != nil {
		r.logger.ErrorContext(ctx, "get profile failed", "user_id", userID, "error", err)

		return nil, fmt.Errorf("get profile: %w", err)
	}

	return &result, nil
}

const (
	readProfileForUpdateQuery = `
		SELECT
			id,
			created_at,
			updated_at,
			name,
			profile_links,
			first_name,
			last_name,
			preferred_name,
			email,
			phone,
			residence_country,
			residence_region,
			residence_city,
			timezone,
			linkedin_url,
			github_url,
			portfolio_url,
			desired_role_titles,
			employment_types,
			work_arrangements,
			preferred_work_locations,
			willing_to_relocate,
			relocation_destinations,
			willing_to_travel,
			notice_period_days,
			availability,
			earliest_start_date,
			professional_headline,
			professional_summary,
			skills,
			employment_history,
			education,
			languages,
			work_authorizations,
			compensation_expectations,
			resumes,
			default_resume_id
		FROM users
		WHERE id = $1
	`
	profileEvidenceOwnershipQuery = `
		SELECT count(*)
		FROM evidence
		WHERE user_id = $1 AND id = ANY($2::uuid[])
	`
	updateProfileQuery = `
		UPDATE users
		SET
			name = :name,
			profile_links = CAST(:profile_links AS jsonb),
			first_name = :first_name,
			last_name = :last_name,
			preferred_name = :preferred_name,
			email = :email,
			phone = :phone,
			residence_country = :residence_country,
			residence_region = :residence_region,
			residence_city = :residence_city,
			timezone = :timezone,
			linkedin_url = :linkedin_url,
			github_url = :github_url,
			portfolio_url = :portfolio_url,
			desired_role_titles = :desired_role_titles,
			employment_types = :employment_types,
			work_arrangements = :work_arrangements,
			preferred_work_locations = :preferred_work_locations,
			willing_to_relocate = :willing_to_relocate,
			relocation_destinations = :relocation_destinations,
			willing_to_travel = :willing_to_travel,
			notice_period_days = :notice_period_days,
			availability = :availability,
			earliest_start_date = :earliest_start_date,
			professional_headline = :professional_headline,
			professional_summary = :professional_summary,
			skills = :skills,
			employment_history = CAST(:employment_history AS jsonb),
			education = CAST(:education AS jsonb),
			languages = CAST(:languages AS jsonb),
			work_authorizations = CAST(:work_authorizations AS jsonb),
			compensation_expectations = CAST(:compensation_expectations AS jsonb),
			resumes = CAST(:resumes AS jsonb),
			default_resume_id = :default_resume_id,
			updated_at = now()
		WHERE id = :id
		RETURNING
			id,
			created_at,
			updated_at,
			name,
			profile_links,
			first_name,
			last_name,
			preferred_name,
			email,
			phone,
			residence_country,
			residence_region,
			residence_city,
			timezone,
			linkedin_url,
			github_url,
			portfolio_url,
			desired_role_titles,
			employment_types,
			work_arrangements,
			preferred_work_locations,
			willing_to_relocate,
			relocation_destinations,
			willing_to_travel,
			notice_period_days,
			availability,
			earliest_start_date,
			professional_headline,
			professional_summary,
			skills,
			employment_history,
			education,
			languages,
			work_authorizations,
			compensation_expectations,
			resumes,
			default_resume_id
	`
)

func (r *ProfileRepository) UpdateProfile(
	ctx context.Context, userID int, update models.ProfileUpdate,
) (*models.UserProfile, error) {
	var result models.UserProfile

	err := withOwnerTransaction(ctx, r.db, userID, func(tx *sqlx.Tx) error {
		var current profileRow
		if err := tx.GetContext(ctx, &current, readProfileForUpdateQuery, userID); err != nil {
			return profileReadError(err)
		}

		profile, err := current.ToDomain()
		if err != nil {
			return err
		}

		if err := applyProfileUpdate(&profile.ProfileDetails, update); err != nil {
			return err
		}

		ids := profileEvidenceIDs(profile)
		if len(ids) > 0 {
			var count int
			if err := tx.GetContext(ctx, &count, profileEvidenceOwnershipQuery, userID, pq.Array(ids)); err != nil {
				return fmt.Errorf("check profile evidence ownership: %w", err)
			}

			if count != len(ids) {
				return ErrProfileEvidenceNotFound
			}
		}

		row, err := profileRowFromDomain(profile)
		if err != nil {
			return err
		}

		query, args, err := sqlx.Named(updateProfileQuery, row)
		if err != nil {
			return fmt.Errorf("bind profile update: %w", err)
		}

		var saved profileRow
		if err := tx.GetContext(ctx, &saved, tx.Rebind(query), args...); err != nil {
			return profileReadError(err)
		}

		result, err = saved.ToDomain()

		return err
	})
	if err != nil {
		r.logger.ErrorContext(ctx, "update profile failed", "user_id", userID, "error", err)

		return nil, fmt.Errorf("update profile: %w", err)
	}

	return &result, nil
}

func profileReadError(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrProfileNotFound
	}

	return fmt.Errorf("read profile: %w", err)
}

func profileEvidenceIDs(profile models.UserProfile) []uuid.UUID {
	ids := make([]uuid.UUID, 0)
	seen := make(map[uuid.UUID]bool)

	add := func(values []uuid.UUID) {
		for _, id := range values {
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	for _, entry := range profile.EmploymentHistory {
		add(entry.EvidenceIDs)
	}

	for _, entry := range profile.Education {
		add(entry.EvidenceIDs)
	}

	return ids
}

func applyProfileField[T any](target *T, update models.Optional[T]) bool {
	if !update.Set {
		return false
	}

	*target = update.Value

	return true
}

func applyProfileUpdate(details *models.ProfileDetails, update models.ProfileUpdate) error {
	if err := validateProfileUpdateCollections(update); err != nil {
		return err
	}

	// Evaluate every field even after finding the first supplied field.
	supplied := []bool{
		applyProfileField(&details.Name, update.Name),
		applyProfileField(&details.ProfileLinks, update.ProfileLinks),
		applyProfileField(&details.FirstName, update.FirstName),
		applyProfileField(&details.LastName, update.LastName),
		applyProfileField(&details.PreferredName, update.PreferredName),
		applyProfileField(&details.Email, update.Email),
		applyProfileField(&details.Phone, update.Phone),
		applyProfileField(&details.ResidenceCountry, update.ResidenceCountry),
		applyProfileField(&details.ResidenceRegion, update.ResidenceRegion),
		applyProfileField(&details.ResidenceCity, update.ResidenceCity),
		applyProfileField(&details.Timezone, update.Timezone),
		applyProfileField(&details.LinkedinURL, update.LinkedinURL),
		applyProfileField(&details.GithubURL, update.GithubURL),
		applyProfileField(&details.PortfolioURL, update.PortfolioURL),
		applyProfileField(&details.DesiredRoleTitles, update.DesiredRoleTitles),
		applyProfileField(&details.EmploymentTypes, update.EmploymentTypes),
		applyProfileField(&details.WorkArrangements, update.WorkArrangements),
		applyProfileField(&details.PreferredWorkLocations, update.PreferredWorkLocations),
		applyProfileField(&details.WillingToRelocate, update.WillingToRelocate),
		applyProfileField(&details.RelocationDestinations, update.RelocationDestinations),
		applyProfileField(&details.WillingToTravel, update.WillingToTravel),
		applyProfileField(&details.NoticePeriodDays, update.NoticePeriodDays),
		applyProfileField(&details.Availability, update.Availability),
		applyProfileField(&details.EarliestStartDate, update.EarliestStartDate),
		applyProfileField(&details.ProfessionalHeadline, update.ProfessionalHeadline),
		applyProfileField(&details.ProfessionalSummary, update.ProfessionalSummary),
		applyProfileField(&details.Skills, update.Skills),
		applyProfileField(&details.EmploymentHistory, update.EmploymentHistory),
		applyProfileField(&details.Education, update.Education),
		applyProfileField(&details.Languages, update.Languages),
		applyProfileField(&details.WorkAuthorizations, update.WorkAuthorizations),
		applyProfileField(&details.CompensationExpectations, update.CompensationExpectations),
		applyProfileField(&details.Resumes, update.Resumes),
		applyProfileField(&details.DefaultResumeID, update.DefaultResumeID),
	}
	if !slices.Contains(supplied, true) {
		return fmt.Errorf("%w: supply at least one profile field", ErrInvalidProfile)
	}

	if update.Availability.Set && (update.Availability.Value == nil || *update.Availability.Value != models.AvailabilityFromDate) {
		if update.EarliestStartDate.Set && update.EarliestStartDate.Value != nil {
			return fmt.Errorf("%w: a start date requires from_date availability", ErrInvalidProfile)
		}

		details.EarliestStartDate = nil
	}

	return detachAndNormalizeProfile(details)
}

func profileUpdateNullList[T any](field models.Optional[[]T]) bool {
	return field.Set && field.Value == nil
}

func validateProfileUpdateCollections(update models.ProfileUpdate) error {
	nulls := []bool{
		profileUpdateNullList(update.ProfileLinks),
		profileUpdateNullList(update.DesiredRoleTitles),
		profileUpdateNullList(update.EmploymentTypes),
		profileUpdateNullList(update.WorkArrangements),
		profileUpdateNullList(update.PreferredWorkLocations),
		profileUpdateNullList(update.RelocationDestinations),
		profileUpdateNullList(update.Skills),
		profileUpdateNullList(update.EmploymentHistory),
		profileUpdateNullList(update.Education),
		profileUpdateNullList(update.Languages),
		profileUpdateNullList(update.WorkAuthorizations),
		profileUpdateNullList(update.CompensationExpectations),
		profileUpdateNullList(update.Resumes),
	}
	if slices.Contains(nulls, true) {
		return profileInvalid("supplied collections must not be null; use an empty list to clear")
	}

	return nil
}

func detachAndNormalizeProfile(details *models.ProfileDetails) error {
	// Detach supplied slices and pointers before normalization.
	// Neither successful saves nor validation failures may mutate the caller's command.
	data, err := json.Marshal(details)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidProfile, err)
	}

	var detached models.ProfileDetails
	if err := json.Unmarshal(data, &detached); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidProfile, err)
	}

	if err := normalizeProfile(&detached); err != nil {
		return err
	}

	*details = detached

	return nil
}

func nonNilProfileSlice[S ~[]E, E any](values S) S {
	if values == nil {
		return S{}
	}

	return values
}

var (
	profileMonthPattern    = regexp.MustCompile(`^[1-9][0-9]{3}-(0[1-9]|1[0-2])$`)
	profileEmailPattern    = regexp.MustCompile(`^[^\s@]+@[^\s@]+\.[^\s@]+$`)
	profilePhonePattern    = regexp.MustCompile(`^\+[1-9][0-9]{6,14}$`)
	profileCurrencyPattern = regexp.MustCompile(`^[A-Z]{3}$`)
)

const profileCountryCodes = " AD AE AF AG AI AL AM AO AQ AR AS AT AU AW AX AZ BA BB BD BE BF BG BH BI BJ BL BM BN BO BQ BR BS BT BV BW BY BZ CA CC CD CF CG CH CI CK CL CM CN CO CR CU CV CW CX CY CZ DE DJ DK DM DO DZ EC EE EG EH ER ES ET FI FJ FK FM FO FR GA GB GD GE GF GG GH GI GL GM GN GP GQ GR GS GT GU GW GY HK HM HN HR HT HU ID IE IL IM IN IO IQ IR IS IT JE JM JO JP KE KG KH KI KM KN KP KR KW KY KZ LA LB LC LI LK LR LS LT LU LV LY MA MC MD ME MF MG MH MK ML MM MN MO MP MQ MR MS MT MU MV MW MX MY MZ NA NC NE NF NG NI NL NO NP NR NU NZ OM PA PE PF PG PH PK PL PM PN PR PS PT PW PY QA RE RO RS RU RW SA SB SC SD SE SG SH SI SJ SK SL SM SN SO SR SS ST SV SX SY SZ TC TD TF TG TH TJ TK TL TM TN TO TR TT TV TW TZ UA UG UM US UY UZ VA VC VE VG VI VN VU WF WS YE YT ZA ZM ZW "

func profileInvalid(field string) error {
	return fmt.Errorf("%w: %s", ErrInvalidProfile, field)
}

func normalizeProfileText(value *string, maximum int, nonempty bool) error {
	*value = strings.TrimSpace(*value)
	if utf8.RuneCountInString(*value) > maximum || (nonempty && *value == "") {
		return profileInvalid("text length")
	}

	return nil
}

// normalizeProfileURL uses Go's URL parser, not Pydantic's complete HttpUrl
// canonicalization. IDNA and default-port normalization remain outside this port.
func normalizeProfileURL(value *string) error {
	*value = strings.TrimSpace(*value)

	parsed, err := url.Parse(*value)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" || len(*value) > 2083 {
		return profileInvalid("HTTP URL")
	}

	if parsed.Path == "" {
		parsed.Path = "/"
	}

	*value = parsed.String()

	return nil
}

func validProfileCountry(value string) bool {
	return len(value) == 2 && strings.Contains(profileCountryCodes, " "+value+" ")
}

func validProfileEmploymentType(value models.ProfileEmploymentType) bool {
	return slices.Contains([]models.ProfileEmploymentType{
		models.ProfileEmploymentTypeFullTime, models.ProfileEmploymentTypePartTime,
		models.ProfileEmploymentTypeContract, models.ProfileEmploymentTypeFreelance,
		models.ProfileEmploymentTypeInternship, models.ProfileEmploymentTypeTemporary,
	}, value)
}

func validateProfileID(id uuid.UUID, seen map[uuid.UUID]bool) error {
	if seen[id] {
		return profileInvalid("duplicate record IDs")
	}

	seen[id] = true

	return nil
}

func normalizeProfileCareer(entry *models.CareerEntry, seen map[uuid.UUID]bool) error {
	if err := validateProfileID(entry.ID, seen); err != nil {
		return err
	}

	entry.EvidenceIDs = nonNilProfileSlice(entry.EvidenceIDs)
	if len(entry.EvidenceIDs) > 1000 {
		return profileInvalid("too many evidence links")
	}

	links := make(map[uuid.UUID]bool)
	for _, id := range entry.EvidenceIDs {
		if links[id] {
			return profileInvalid("duplicate evidence links")
		}

		links[id] = true
	}

	for _, month := range []*string{entry.StartMonth, entry.EndMonth} {
		if month != nil {
			*month = strings.TrimSpace(*month)
			if !profileMonthPattern.MatchString(*month) {
				return profileInvalid("career month")
			}
		}
	}

	if entry.StartMonth != nil && entry.EndMonth != nil && *entry.EndMonth < *entry.StartMonth {
		return profileInvalid("end month precedes start month")
	}

	return nil
}

func normalizeProfile(details *models.ProfileDetails) error {
	for _, normalize := range []func(*models.ProfileDetails) error{
		normalizeProfileTexts, normalizeProfileLists, normalizeProfileAvailability, normalizeProfileRecords,
	} {
		if err := normalize(details); err != nil {
			return err
		}
	}

	return nil
}

func normalizeProfileTexts(details *models.ProfileDetails) error {
	texts := []*string{
		details.Name, details.FirstName, details.LastName, details.PreferredName,
		details.Email, details.Phone, details.ResidenceCountry, details.ResidenceRegion,
		details.ResidenceCity, details.Timezone, details.ProfessionalHeadline,
	}
	for _, text := range texts {
		if text != nil {
			if err := normalizeProfileText(text, 1000, true); err != nil {
				return err
			}
		}
	}

	if details.ProfessionalSummary != nil {
		if err := normalizeProfileText(details.ProfessionalSummary, 10000, false); err != nil {
			return err
		}
	}

	if details.ResidenceCountry != nil && !validProfileCountry(*details.ResidenceCountry) {
		return profileInvalid("residence country")
	}

	if details.Email != nil && !profileEmailPattern.MatchString(*details.Email) {
		return profileInvalid("email")
	}

	if details.Phone != nil {
		if err := normalizeProfilePhone(details.Phone); err != nil {
			return err
		}
	}

	if details.Timezone != nil {
		if *details.Timezone == "Local" || *details.Timezone == "" {
			return profileInvalid("IANA timezone")
		}

		if _, err := time.LoadLocation(*details.Timezone); err != nil {
			return profileInvalid("IANA timezone")
		}
	}

	for _, value := range []*string{details.LinkedinURL, details.GithubURL, details.PortfolioURL} {
		if value != nil {
			if err := normalizeProfileURL(value); err != nil {
				return err
			}
		}
	}

	return nil
}

func normalizeProfilePhone(phone *string) error {
	value := strings.Map(func(char rune) rune {
		if unicode.IsSpace(char) || strings.ContainsRune("()-", char) {
			return -1
		}

		return char
	}, *phone)
	if !profilePhonePattern.MatchString(value) {
		return profileInvalid("phone")
	}

	*phone = value

	return nil
}

func normalizeProfileLists(details *models.ProfileDetails) error {
	details.ProfileLinks = nonNilProfileSlice(details.ProfileLinks)
	if len(details.ProfileLinks) > 100 {
		return profileInvalid("too many profile links")
	}

	for index := range details.ProfileLinks {
		if err := normalizeProfileURL(&details.ProfileLinks[index]); err != nil {
			return err
		}
	}

	lists := []struct {
		values *[]string
		limit  int
	}{
		{&details.DesiredRoleTitles, 100}, {&details.PreferredWorkLocations, 100},
		{&details.RelocationDestinations, 100}, {&details.Skills, 1000},
	}
	for _, list := range lists {
		*list.values = nonNilProfileSlice(*list.values)
		if len(*list.values) > list.limit {
			return profileInvalid("too many list entries")
		}

		for index := range *list.values {
			if err := normalizeProfileText(&(*list.values)[index], 1000, true); err != nil {
				return err
			}
		}
	}

	details.EmploymentTypes = nonNilProfileSlice(details.EmploymentTypes)
	for _, value := range details.EmploymentTypes {
		if !validProfileEmploymentType(value) {
			return profileInvalid("employment type")
		}
	}

	details.WorkArrangements = nonNilProfileSlice(details.WorkArrangements)
	for _, value := range details.WorkArrangements {
		if value != models.WorkArrangementRemote && value != models.WorkArrangementHybrid && value != models.WorkArrangementOnSite {
			return profileInvalid("work arrangement")
		}
	}

	return nil
}

func normalizeProfileAvailability(details *models.ProfileDetails) error {
	if details.NoticePeriodDays != nil && *details.NoticePeriodDays < 0 {
		return profileInvalid("notice period")
	}

	if details.Availability != nil && *details.Availability == models.AvailabilityFromDate {
		if details.EarliestStartDate == nil {
			return profileInvalid("from_date availability requires a start date")
		}
	} else {
		if details.Availability != nil && *details.Availability != models.AvailabilityImmediately {
			return profileInvalid("availability")
		}

		if details.EarliestStartDate != nil {
			return profileInvalid("a start date requires from_date availability")
		}
	}

	if details.EarliestStartDate != nil {
		date, err := time.Parse(time.DateOnly, *details.EarliestStartDate)
		if err != nil || date.Year() < 1 {
			return profileInvalid("earliest start date")
		}
	}

	return nil
}

func normalizeProfileRecords(details *models.ProfileDetails) error {
	details.EmploymentHistory = nonNilProfileSlice(details.EmploymentHistory)
	details.Education = nonNilProfileSlice(details.Education)
	details.Languages = nonNilProfileSlice(details.Languages)
	details.WorkAuthorizations = nonNilProfileSlice(details.WorkAuthorizations)
	details.CompensationExpectations = nonNilProfileSlice(details.CompensationExpectations)
	details.Resumes = nonNilProfileSlice(details.Resumes)

	if len(details.EmploymentHistory) > 200 || len(details.Education) > 200 || len(details.Languages) > 100 ||
		len(details.WorkAuthorizations) > 250 || len(details.CompensationExpectations) > 100 || len(details.Resumes) > 100 {
		return profileInvalid("too many profile records")
	}

	for _, normalize := range []func(*models.ProfileDetails) error{
		normalizeProfileEmployment, normalizeProfileEducation, normalizeProfileLanguages,
		normalizeProfileAuthorizations, normalizeProfileCompensation, normalizeProfileResumes,
	} {
		if err := normalize(details); err != nil {
			return err
		}
	}

	return nil
}

func normalizeProfileEmployment(details *models.ProfileDetails) error {
	seen := make(map[uuid.UUID]bool)

	for index := range details.EmploymentHistory {
		entry := &details.EmploymentHistory[index]
		if err := normalizeProfileCareer(&entry.CareerEntry, seen); err != nil {
			return err
		}

		if err := normalizeProfileOptionalTexts(entry.Company, entry.Title, entry.Location); err != nil {
			return err
		}

		if entry.EmploymentType != nil && !validProfileEmploymentType(*entry.EmploymentType) {
			return profileInvalid("employment type")
		}

		if entry.IsCurrent != nil && *entry.IsCurrent && entry.EndMonth != nil {
			return profileInvalid("current role cannot have an end month")
		}
	}

	return nil
}

func normalizeProfileEducation(details *models.ProfileDetails) error {
	seen := make(map[uuid.UUID]bool)

	for index := range details.Education {
		entry := &details.Education[index]
		if err := normalizeProfileCareer(&entry.CareerEntry, seen); err != nil {
			return err
		}

		if err := normalizeProfileOptionalTexts(entry.Institution, entry.Qualification, entry.FieldOfStudy); err != nil {
			return err
		}
	}

	return nil
}

func normalizeProfileLanguages(details *models.ProfileDetails) error {
	seen := make(map[uuid.UUID]bool)

	for index := range details.Languages {
		entry := &details.Languages[index]
		if err := validateProfileID(entry.ID, seen); err != nil {
			return err
		}

		if err := normalizeProfileOptionalTexts(entry.Language); err != nil {
			return err
		}

		if entry.Proficiency != nil && !slices.Contains([]models.LanguageProficiency{
			models.LanguageProficiencyBasic, models.LanguageProficiencyIntermediate,
			models.LanguageProficiencyAdvanced, models.LanguageProficiencyFluent, models.LanguageProficiencyNative,
		}, *entry.Proficiency) {
			return profileInvalid("language proficiency")
		}
	}

	return nil
}

func normalizeProfileAuthorizations(details *models.ProfileDetails) error {
	seen := make(map[uuid.UUID]bool)
	countries := make(map[string]bool)

	for index := range details.WorkAuthorizations {
		entry := &details.WorkAuthorizations[index]
		if err := validateProfileID(entry.ID, seen); err != nil {
			return err
		}

		entry.Country = strings.TrimSpace(entry.Country)
		if !validProfileCountry(entry.Country) || countries[entry.Country] {
			return profileInvalid("work authorization country must be valid and unique")
		}

		countries[entry.Country] = true
	}

	return nil
}

func normalizeProfileCompensation(details *models.ProfileDetails) error {
	seen := make(map[uuid.UUID]bool)

	for index := range details.CompensationExpectations {
		entry := &details.CompensationExpectations[index]
		if err := validateProfileID(entry.ID, seen); err != nil {
			return err
		}

		entry.Currency = strings.TrimSpace(entry.Currency)
		if !profileCurrencyPattern.MatchString(entry.Currency) ||
			(entry.EmploymentType != nil && !validProfileEmploymentType(*entry.EmploymentType)) ||
			(entry.Period != models.CompensationPeriodHourly && entry.Period != models.CompensationPeriodMonthly && entry.Period != models.CompensationPeriodAnnual) ||
			(entry.Basis != models.CompensationBasisGross && entry.Basis != models.CompensationBasisNet) {
			return profileInvalid("compensation currency, employment type, period or basis")
		}

		for _, value := range []*float64{entry.Minimum, entry.Maximum} {
			if value != nil && (*value < 0 || math.IsNaN(*value) || math.IsInf(*value, 0)) {
				return profileInvalid("compensation bounds")
			}
		}

		if entry.Minimum != nil && entry.Maximum != nil && *entry.Minimum > *entry.Maximum {
			return profileInvalid("minimum compensation exceeds maximum")
		}
	}

	return nil
}

func normalizeProfileResumes(details *models.ProfileDetails) error {
	seen := make(map[uuid.UUID]bool)

	for index := range details.Resumes {
		entry := &details.Resumes[index]
		if err := validateProfileID(entry.ID, seen); err != nil {
			return err
		}

		if err := normalizeProfileText(&entry.Label, 1000, true); err != nil {
			return err
		}

		if err := normalizeProfileURL(&entry.URL); err != nil {
			return err
		}
	}

	if details.DefaultResumeID != nil && !seen[*details.DefaultResumeID] {
		return profileInvalid("default resume must reference a saved resume entry")
	}

	return nil
}

func normalizeProfileOptionalTexts(values ...*string) error {
	for _, value := range values {
		if value != nil {
			if err := normalizeProfileText(value, 1000, true); err != nil {
				return err
			}
		}
	}

	return nil
}
