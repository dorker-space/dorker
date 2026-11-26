package handlers

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"dorker/internal/logger"
	"dorker/internal/models"
	"dorker/internal/services"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
)

const isoCountryCodes = "AD AE AF AG AI AL AM AO AQ AR AS AT AU AW AX AZ BA BB BD BE BF BG BH BI BJ BL BM BN BO BQ BR BS BT BV BW BY BZ CA CC CD CF CG CH CI CK CL CM CN CO CR CU CV CW CX CY CZ DE DJ DK DM DO DZ EC EE EG EH ER ES ET FI FJ FK FM FO FR GA GB GD GE GF GG GH GI GL GM GN GP GQ GR GS GT GU GW GY HK HM HN HR HT HU ID IE IL IM IN IO IQ IR IS IT JE JM JO JP KE KG KH KI KM KN KP KR KW KY KZ LA LB LC LI LK LR LS LT LU LV LY MA MC MD ME MF MG MH MK ML MM MN MO MP MQ MR MS MT MU MV MW MX MY MZ NA NC NE NF NG NI NL NO NP NR NU NZ OM PA PE PF PG PH PK PL PM PN PR PS PT PW PY QA RE RO RS RU RW SA SB SC SD SE SG SH SI SJ SK SL SM SN SO SR SS ST SV SX SY SZ TC TD TF TG TH TJ TK TL TM TN TO TR TT TV TW TZ UA UG UM US UY UZ VA VC VE VG VI VN VU WF WS YE YT ZA ZM ZW"

var (
	profileOptionsOnce  sync.Once
	cachedTimezonesList []string
)

// ProfileService defines domain operations consumed by ProfileHandler.
type ProfileService interface {
	GetProfile(ctx context.Context) (*models.UserProfile, error)
	UpdateProfile(ctx context.Context, update models.ProfileUpdate) (*models.UserProfile, error)
}

// ProfileHandler exposes HTTP endpoints for reading and updating the candidate profile.
type ProfileHandler struct {
	service ProfileService
	logger  logger.Logger
}

// NewProfileHandler constructs a ProfileHandler with validated dependencies.
func NewProfileHandler(service ProfileService, logger logger.Logger) (*ProfileHandler, error) {
	if service == nil {
		return nil, ErrNilService
	}

	if logger == nil {
		return nil, ErrNilLogger
	}

	return &ProfileHandler{
		service: service,
		logger:  logger,
	}, nil
}

// RegisterRoutes mounts profile options, read, and patch routes onto router.
func (h *ProfileHandler) RegisterRoutes(router *mux.Router) {
	router.HandleFunc("/api/profile/options", h.GetOptions).Methods(http.MethodGet)
	router.HandleFunc("/api/profile", h.GetProfile).Methods(http.MethodGet)
	router.HandleFunc("/api/profile", h.UpdateProfile).Methods(http.MethodPatch)
}

// GetOptions returns sorted ISO-3166-1 country codes and IANA timezone names.
func (h *ProfileHandler) GetOptions(w http.ResponseWriter, _ *http.Request) {
	countries := strings.Fields(isoCountryCodes)
	slices.Sort(countries)

	profileOptionsOnce.Do(func() {
		cachedTimezonesList = loadAvailableTimezones()
	})

	tzs := make([]string, len(cachedTimezonesList))
	copy(tzs, cachedTimezonesList)

	WriteJSONResponse(w, http.StatusOK, models.ProfileOptions{
		Countries: countries,
		Timezones: tzs,
	})
}

// GetProfile returns the persisted structured profile for the configured owner.
func (h *ProfileHandler) GetProfile(w http.ResponseWriter, r *http.Request) {
	profile, err := h.service.GetProfile(r.Context())
	if err != nil {
		h.writeProfileError(w, err, "failed to load profile")

		return
	}

	WriteJSONResponse(w, http.StatusOK, profile)
}

// UpdateProfile validates and applies a partial profile update.
func (h *ProfileHandler) UpdateProfile(w http.ResponseWriter, r *http.Request) {
	update, err := decodeProfilePatch(r.Body)
	if err != nil {
		WriteErrorResponse(w, http.StatusUnprocessableEntity, detailInvalidBody)

		return
	}

	profile, err := h.service.UpdateProfile(r.Context(), update)
	if err != nil {
		h.writeProfileError(w, err, "failed to update profile")

		return
	}

	WriteJSONResponse(w, http.StatusOK, profile)
}

func (h *ProfileHandler) writeProfileError(w http.ResponseWriter, err error, logMsg string) {
	switch {
	case errors.Is(err, services.ErrProfileNotFound), errors.Is(err, services.ErrProfileEvidenceNotFound):
		WriteErrorResponse(w, http.StatusNotFound, err.Error())
	case errors.Is(err, services.ErrInvalidProfile):
		WriteErrorResponse(w, http.StatusUnprocessableEntity, stripErrorPrefix(err, services.ErrInvalidProfile))
	default:
		writeInternalError(w, h.logger, logMsg, err)
	}
}

type rawProfilePatch struct {
	Name                     json.RawMessage `json:"name"`
	ProfileLinks             json.RawMessage `json:"profile_links"`
	FirstName                json.RawMessage `json:"first_name"`
	LastName                 json.RawMessage `json:"last_name"`
	PreferredName            json.RawMessage `json:"preferred_name"`
	Email                    json.RawMessage `json:"email"`
	Phone                    json.RawMessage `json:"phone"`
	ResidenceCountry         json.RawMessage `json:"residence_country"`
	ResidenceRegion          json.RawMessage `json:"residence_region"`
	ResidenceCity            json.RawMessage `json:"residence_city"`
	Timezone                 json.RawMessage `json:"timezone"`
	LinkedinURL              json.RawMessage `json:"linkedin_url"`
	GithubURL                json.RawMessage `json:"github_url"`
	PortfolioURL             json.RawMessage `json:"portfolio_url"`
	DesiredRoleTitles        json.RawMessage `json:"desired_role_titles"`
	EmploymentTypes          json.RawMessage `json:"employment_types"`
	WorkArrangements         json.RawMessage `json:"work_arrangements"`
	PreferredWorkLocations   json.RawMessage `json:"preferred_work_locations"`
	WillingToRelocate        json.RawMessage `json:"willing_to_relocate"`
	RelocationDestinations   json.RawMessage `json:"relocation_destinations"`
	WillingToTravel          json.RawMessage `json:"willing_to_travel"`
	NoticePeriodDays         json.RawMessage `json:"notice_period_days"`
	Availability             json.RawMessage `json:"availability"`
	EarliestStartDate        json.RawMessage `json:"earliest_start_date"`
	ProfessionalHeadline     json.RawMessage `json:"professional_headline"`
	ProfessionalSummary      json.RawMessage `json:"professional_summary"`
	Skills                   json.RawMessage `json:"skills"`
	EmploymentHistory        json.RawMessage `json:"employment_history"`
	Education                json.RawMessage `json:"education"`
	Languages                json.RawMessage `json:"languages"`
	WorkAuthorizations       json.RawMessage `json:"work_authorizations"`
	CompensationExpectations json.RawMessage `json:"compensation_expectations"`
	Resumes                  json.RawMessage `json:"resumes"`
	DefaultResumeID          json.RawMessage `json:"default_resume_id"`
}

func decodeProfilePatch(r io.Reader) (models.ProfileUpdate, error) {
	var raw rawProfilePatch
	if err := DecodeStrictJSON(r, &raw); err != nil {
		return models.ProfileUpdate{}, err
	}

	var update models.ProfileUpdate

	supplied := false

	for _, decode := range []func(*rawProfilePatch, *models.ProfileUpdate) (bool, error){
		decodeProfileTextScalars,
		decodeProfileTypedScalars,
		decodeProfileLists,
		decodeProfileNestedRecords,
	} {
		ok, err := decode(&raw, &update)
		if err != nil {
			return models.ProfileUpdate{}, err
		}

		if ok {
			supplied = true
		}
	}

	if !supplied {
		return models.ProfileUpdate{}, fmt.Errorf("%w: supply at least one profile field", ErrInvalidPayload)
	}

	return update, nil
}

func decodeProfileTextScalars(raw *rawProfilePatch, update *models.ProfileUpdate) (bool, error) {
	bindings := []struct {
		src json.RawMessage
		dst *models.Optional[*string]
	}{
		{raw.Name, &update.Name},
		{raw.FirstName, &update.FirstName},
		{raw.LastName, &update.LastName},
		{raw.PreferredName, &update.PreferredName},
		{raw.Email, &update.Email},
		{raw.Phone, &update.Phone},
		{raw.ResidenceCountry, &update.ResidenceCountry},
		{raw.ResidenceRegion, &update.ResidenceRegion},
		{raw.ResidenceCity, &update.ResidenceCity},
		{raw.Timezone, &update.Timezone},
		{raw.LinkedinURL, &update.LinkedinURL},
		{raw.GithubURL, &update.GithubURL},
		{raw.PortfolioURL, &update.PortfolioURL},
		{raw.EarliestStartDate, &update.EarliestStartDate},
		{raw.ProfessionalHeadline, &update.ProfessionalHeadline},
		{raw.ProfessionalSummary, &update.ProfessionalSummary},
	}

	supplied := false

	for _, binding := range bindings {
		ok, err := decodeOptionalPtr(binding.src, binding.dst)
		if err != nil {
			return false, err
		}

		if ok {
			supplied = true
		}
	}

	return supplied, nil
}

func decodeProfileTypedScalars(raw *rawProfilePatch, update *models.ProfileUpdate) (bool, error) {
	results := []error{}
	supplied := false

	check := func(ok bool, err error) {
		if err != nil {
			results = append(results, err)
		} else if ok {
			supplied = true
		}
	}

	check(decodeOptionalPtr(raw.WillingToRelocate, &update.WillingToRelocate))
	check(decodeOptionalPtr(raw.WillingToTravel, &update.WillingToTravel))
	check(decodeOptionalPtr(raw.NoticePeriodDays, &update.NoticePeriodDays))
	check(decodeOptionalPtr(raw.Availability, &update.Availability))
	check(decodeOptionalPtr(raw.DefaultResumeID, &update.DefaultResumeID))

	if len(results) > 0 {
		return false, results[0]
	}

	return supplied, nil
}

func decodeProfileLists(raw *rawProfilePatch, update *models.ProfileUpdate) (bool, error) {
	supplied := false

	for _, binding := range []struct {
		src json.RawMessage
		dst *models.Optional[[]string]
	}{
		{raw.ProfileLinks, &update.ProfileLinks},
		{raw.DesiredRoleTitles, &update.DesiredRoleTitles},
		{raw.PreferredWorkLocations, &update.PreferredWorkLocations},
		{raw.RelocationDestinations, &update.RelocationDestinations},
		{raw.Skills, &update.Skills},
	} {
		ok, err := decodeOptionalSlice(binding.src, binding.dst)
		if err != nil {
			return false, err
		}

		if ok {
			supplied = true
		}
	}

	if ok, err := decodeOptionalSlice(raw.EmploymentTypes, &update.EmploymentTypes); err != nil {
		return false, err
	} else if ok {
		supplied = true
	}

	if ok, err := decodeOptionalSlice(raw.WorkArrangements, &update.WorkArrangements); err != nil {
		return false, err
	} else if ok {
		supplied = true
	}

	return supplied, nil
}

func decodeProfileNestedRecords(raw *rawProfilePatch, update *models.ProfileUpdate) (bool, error) {
	results := []error{}
	supplied := false

	check := func(ok bool, err error) {
		if err != nil {
			results = append(results, err)
		} else if ok {
			supplied = true
		}
	}

	check(decodeOptionalRecordSlice(raw.EmploymentHistory, &update.EmploymentHistory, func(e *models.EmploymentEntry) *uuid.UUID {
		return &e.ID
	}))
	check(decodeOptionalRecordSlice(raw.Education, &update.Education, func(e *models.EducationEntry) *uuid.UUID {
		return &e.ID
	}))
	check(decodeOptionalRecordSlice(raw.Languages, &update.Languages, func(e *models.LanguageEntry) *uuid.UUID {
		return &e.ID
	}))
	check(decodeOptionalRecordSlice(raw.WorkAuthorizations, &update.WorkAuthorizations, func(e *models.WorkAuthorization) *uuid.UUID {
		return &e.ID
	}))
	check(decodeOptionalRecordSlice(raw.CompensationExpectations, &update.CompensationExpectations, func(e *models.CompensationExpectation) *uuid.UUID {
		return &e.ID
	}))
	check(decodeOptionalRecordSlice(raw.Resumes, &update.Resumes, func(e *models.ResumeEntry) *uuid.UUID {
		return &e.ID
	}))

	if len(results) > 0 {
		return false, results[0]
	}

	return supplied, nil
}

func decodeOptionalPtr[T any](raw json.RawMessage, dst *models.Optional[*T]) (bool, error) {
	if len(raw) == 0 {
		return false, nil
	}

	if isJSONNull(raw) {
		*dst = models.Optional[*T]{Set: true, Value: nil}

		return true, nil
	}

	var value T
	if err := DecodeStrictJSON(bytes.NewReader(raw), &value); err != nil {
		return false, err
	}

	*dst = models.Optional[*T]{Set: true, Value: &value}

	return true, nil
}

func decodeOptionalSlice[T any](raw json.RawMessage, dst *models.Optional[[]T]) (bool, error) {
	if len(raw) == 0 {
		return false, nil
	}

	if isJSONNull(raw) {
		return false, fmt.Errorf("%w: collection cannot be null", ErrInvalidPayload)
	}

	var elements []json.RawMessage
	if err := json.Unmarshal(raw, &elements); err != nil || elements == nil {
		return false, fmt.Errorf("%w: expected JSON array", ErrInvalidPayload)
	}

	values := make([]T, 0, len(elements))

	for _, elem := range elements {
		var value T
		if err := DecodeStrictJSON(bytes.NewReader(elem), &value); err != nil {
			return false, err
		}

		values = append(values, value)
	}

	*dst = models.Optional[[]T]{Set: true, Value: values}

	return true, nil
}

func decodeOptionalRecordSlice[T any](
	raw json.RawMessage, dst *models.Optional[[]T], idPtr func(*T) *uuid.UUID,
) (bool, error) {
	if len(raw) == 0 {
		return false, nil
	}

	if isJSONNull(raw) {
		return false, fmt.Errorf("%w: collection cannot be null", ErrInvalidPayload)
	}

	var elements []json.RawMessage
	if err := json.Unmarshal(raw, &elements); err != nil || elements == nil {
		return false, fmt.Errorf("%w: expected JSON array", ErrInvalidPayload)
	}

	values := make([]T, 0, len(elements))

	for _, elem := range elements {
		item, err := decodeNestedRecord(elem, idPtr)
		if err != nil {
			return false, err
		}

		values = append(values, item)
	}

	*dst = models.Optional[[]T]{Set: true, Value: values}

	return true, nil
}

func decodeNestedRecord[T any](elem json.RawMessage, idPtr func(*T) *uuid.UUID) (T, error) {
	var zero T

	var item T
	if err := DecodeStrictJSON(bytes.NewReader(elem), &item); err != nil {
		return zero, err
	}

	var probe struct {
		ID json.RawMessage `json:"id"`
	}

	if err := json.Unmarshal(elem, &probe); err != nil {
		return zero, fmt.Errorf("%w: %w", ErrInvalidPayload, err)
	}

	if len(probe.ID) == 0 {
		generatedID, err := uuid.NewV7()
		if err != nil {
			return zero, fmt.Errorf("generate nested record ID: %w", err)
		}

		*idPtr(&item) = generatedID
	} else if isJSONNull(probe.ID) {
		return zero, fmt.Errorf("%w: record id cannot be null", ErrInvalidPayload)
	}

	return item, nil
}

func loadAvailableTimezones() []string {
	seen := map[string]struct{}{"UTC": {}}

	for _, tabPath := range []string{"/usr/share/zoneinfo/zone.tab", "/usr/share/zoneinfo/zone1970.tab"} {
		if addTimezonesFromTab(tabPath, seen) {
			break
		}
	}

	if len(seen) == 1 {
		addTimezonesFromGoZip(seen)
	}

	if len(seen) == 1 {
		for _, fallback := range []string{"America/New_York", "Europe/Kyiv", "Europe/London"} {
			seen[fallback] = struct{}{}
		}
	}

	zones := make([]string, 0, len(seen))
	for tz := range seen {
		zones = append(zones, tz)
	}

	slices.Sort(zones)

	return zones
}

func addTimezonesFromTab(path string, seen map[string]struct{}) bool {
	file, err := os.Open(path) // #nosec G304 -- fixed OS tzdata path
	if err != nil {
		return false
	}

	defer func() { _ = file.Close() }()

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}

		recordValidTimezone(fields[2], seen)
	}

	return len(seen) > 1
}

func addTimezonesFromGoZip(seen map[string]struct{}) {
	goroot := os.Getenv("GOROOT")
	if goroot == "" {
		return
	}

	reader, err := zip.OpenReader(filepath.Join(goroot, "lib", "time", "zoneinfo.zip"))
	if err != nil {
		return
	}

	defer func() { _ = reader.Close() }()

	for _, file := range reader.File {
		if file.FileInfo().IsDir() || strings.HasSuffix(file.Name, ".tab") {
			continue
		}

		recordValidTimezone(file.Name, seen)
	}
}

func recordValidTimezone(tz string, seen map[string]struct{}) {
	if tz == "" || tz == "Local" {
		return
	}

	if _, err := time.LoadLocation(tz); err == nil {
		seen[tz] = struct{}{}
	}
}
