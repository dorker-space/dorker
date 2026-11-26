package repositories_test

import (
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"dorker/internal/models"
	"dorker/internal/repositories"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func profileTestPointer[T any](value T) *T {
	return &value
}

func profileTestSupplied[T any](value T) models.Optional[T] {
	return models.Optional[T]{Set: true, Value: value}
}

func newProfileMock(t *testing.T) (*repositories.ProfileRepository, sqlmock.Sqlmock) {
	t.Helper()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)

	t.Cleanup(func() {
		assert.NoError(t, mock.ExpectationsWereMet())
		mock.ExpectClose()
		assert.NoError(t, db.Close())
	})

	repo, err := repositories.NewProfileRepository(sqlx.NewDb(db, "postgres"), &repositories.Config{}, repositoryLogger(t))
	require.NoError(t, err)

	return repo, mock
}

func expectProfileOwner(mock sqlmock.Sqlmock) {
	mock.ExpectBegin()
	mock.ExpectExec(`INSERT INTO users`).WithArgs(17).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT id FROM users WHERE id = \$1 FOR UPDATE`).WithArgs(17).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(17))
}

func profileTestRows(t *testing.T, details models.ProfileDetails) *sqlmock.Rows {
	t.Helper()

	jsonValue := func(value any) string {
		data, err := json.Marshal(value)
		require.NoError(t, err)

		return string(data)
	}

	var availability any
	if details.Availability != nil {
		availability = string(*details.Availability)
	}

	var startDate any

	if details.EarliestStartDate != nil {
		date, err := time.Parse(time.DateOnly, *details.EarliestStartDate)
		require.NoError(t, err)

		startDate = date
	}

	return sqlmock.NewRows([]string{
		"id", "created_at", "updated_at", "name", "first_name", "last_name", "skills",
		"willing_to_relocate", "availability", "earliest_start_date", "notice_period_days",
		"profile_links", "employment_history", "education", "languages", "work_authorizations",
		"compensation_expectations", "resumes", "default_resume_id", "residence_country",
	}).AddRow(
		17, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.Now().UTC(),
		details.Name, details.FirstName, details.LastName, pq.Array(details.Skills),
		details.WillingToRelocate, availability, startDate, details.NoticePeriodDays,
		jsonValue(profileEmptyList(details.ProfileLinks)), jsonValue(profileEmptyList(details.EmploymentHistory)),
		jsonValue(profileEmptyList(details.Education)), jsonValue(profileEmptyList(details.Languages)),
		jsonValue(profileEmptyList(details.WorkAuthorizations)), jsonValue(profileEmptyList(details.CompensationExpectations)),
		jsonValue(profileEmptyList(details.Resumes)), details.DefaultResumeID, details.ResidenceCountry,
	)
}

type profileJSONArgument struct {
	value any
}

func (argument profileJSONArgument) Match(value driver.Value) bool {
	data, ok := value.([]byte)
	if !ok {
		return false
	}

	var actual any
	if json.Unmarshal(data, &actual) != nil {
		return false
	}

	expectedData, err := json.Marshal(argument.value)
	if err != nil {
		return false
	}

	var expected any
	if json.Unmarshal(expectedData, &expected) != nil {
		return false
	}

	actualData, err := json.Marshal(actual)
	if err != nil {
		return false
	}

	normalizedExpected, err := json.Marshal(expected)

	return err == nil && string(actualData) == string(normalizedExpected)
}

func profileEmptyList[T any](values []T) []T {
	if values == nil {
		return []T{}
	}

	return values
}

func profileWriteArgs(details models.ProfileDetails) []driver.Value {
	var availability any
	if details.Availability != nil {
		availability = string(*details.Availability)
	}

	var startDate any

	if details.EarliestStartDate != nil {
		date, _ := time.Parse(time.DateOnly, *details.EarliestStartDate)
		startDate = date
	}

	employmentTypes := make([]string, len(details.EmploymentTypes))
	for index, value := range details.EmploymentTypes {
		employmentTypes[index] = string(value)
	}

	arrangements := make([]string, len(details.WorkArrangements))
	for index, value := range details.WorkArrangements {
		arrangements[index] = string(value)
	}

	return []driver.Value{
		details.Name, profileJSONArgument{profileEmptyList(details.ProfileLinks)},
		details.FirstName, details.LastName, details.PreferredName, details.Email, details.Phone,
		details.ResidenceCountry, details.ResidenceRegion, details.ResidenceCity, details.Timezone,
		details.LinkedinURL, details.GithubURL, details.PortfolioURL,
		pq.Array(profileEmptyList(details.DesiredRoleTitles)), pq.Array(employmentTypes), pq.Array(arrangements),
		pq.Array(profileEmptyList(details.PreferredWorkLocations)), details.WillingToRelocate,
		pq.Array(profileEmptyList(details.RelocationDestinations)), details.WillingToTravel,
		details.NoticePeriodDays, availability, startDate, details.ProfessionalHeadline, details.ProfessionalSummary,
		pq.Array(profileEmptyList(details.Skills)),
		profileJSONArgument{profileEmptyList(details.EmploymentHistory)},
		profileJSONArgument{profileEmptyList(details.Education)},
		profileJSONArgument{profileEmptyList(details.Languages)},
		profileJSONArgument{profileEmptyList(details.WorkAuthorizations)},
		profileJSONArgument{profileEmptyList(details.CompensationExpectations)},
		profileJSONArgument{profileEmptyList(details.Resumes)}, details.DefaultResumeID, 17,
	}
}

func TestProfileConstructorChecksDependencies(t *testing.T) {
	_, err := repositories.NewProfileRepository(nil, &repositories.Config{}, repositoryLogger(t))
	require.ErrorIs(t, err, repositories.ErrNilDB)

	db, _, err := sqlmock.New()
	require.NoError(t, err)

	defer func() { _ = db.Close() }()

	_, err = repositories.NewProfileRepository(sqlx.NewDb(db, "postgres"), nil, repositoryLogger(t))
	require.ErrorIs(t, err, repositories.ErrNilConfig)
}

func TestGetProfileBootstrapsAndReturnsEmptyArrays(t *testing.T) {
	repo, mock := newProfileMock(t)
	expectProfileOwner(mock)
	mock.ExpectQuery(`SELECT .* FROM users WHERE id = \$1`).WithArgs(17).
		WillReturnRows(profileTestRows(t, models.ProfileDetails{}))
	mock.ExpectCommit()

	profile, err := repo.GetProfile(t.Context(), 17)
	require.NoError(t, err)
	require.NotNil(t, profile)
	assert.Equal(t, 17, profile.ID)
	assert.Nil(t, profile.FirstName)
	assert.Equal(t, []string{}, profile.Skills)
	assert.Equal(t, []models.EducationEntry{}, profile.Education)

	data, err := json.Marshal(profile)
	require.NoError(t, err)
	assert.Contains(t, string(data), `"resumes":[]`)
	assert.Contains(t, string(data), `"employment_history":[]`)
}

func TestUpdateProfilePreservesOmissionsClearsNullAndReplacesLists(t *testing.T) {
	current := models.ProfileDetails{
		FirstName: profileTestPointer("Clear"), LastName: profileTestPointer("Keep"),
		Skills: []string{"Python", "Go"}, WillingToRelocate: profileTestPointer(false),
	}
	expected := current
	expected.FirstName = nil
	expected.Skills = []string{"Rust"}
	repo, mock := newProfileMock(t)
	expectProfileOwner(mock)
	mock.ExpectQuery(`SELECT .* FROM users`).WithArgs(17).WillReturnRows(profileTestRows(t, current))
	mock.ExpectQuery(`UPDATE users SET`).WithArgs(profileWriteArgs(expected)...).
		WillReturnRows(profileTestRows(t, expected))
	mock.ExpectCommit()

	profile, err := repo.UpdateProfile(t.Context(), 17, models.ProfileUpdate{
		FirstName: profileTestSupplied[*string](nil), Skills: profileTestSupplied([]string{"Rust"}),
	})
	require.NoError(t, err)
	assert.Nil(t, profile.FirstName)
	assert.Equal(t, current.LastName, profile.LastName)
	assert.Equal(t, []string{"Rust"}, profile.Skills)
	assert.Equal(t, profileTestPointer(false), profile.WillingToRelocate)
}

func TestUpdateProfileAvailabilityClearsDateButKeepsNotice(t *testing.T) {
	for _, choice := range []*models.Availability{nil, profileTestPointer(models.AvailabilityImmediately)} {
		t.Run("choice", func(t *testing.T) {
			current := models.ProfileDetails{
				Availability:      profileTestPointer(models.AvailabilityFromDate),
				EarliestStartDate: profileTestPointer("2030-01-01"), NoticePeriodDays: profileTestPointer(14),
			}
			expected := current
			expected.Availability = choice
			expected.EarliestStartDate = nil
			repo, mock := newProfileMock(t)
			expectProfileOwner(mock)
			mock.ExpectQuery(`SELECT .* FROM users`).WithArgs(17).WillReturnRows(profileTestRows(t, current))
			mock.ExpectQuery(`UPDATE users SET`).WithArgs(profileWriteArgs(expected)...).
				WillReturnRows(profileTestRows(t, expected))
			mock.ExpectCommit()

			profile, err := repo.UpdateProfile(t.Context(), 17, models.ProfileUpdate{
				Availability: profileTestSupplied(choice),
			})
			require.NoError(t, err)
			assert.Nil(t, profile.EarliestStartDate)
			assert.Equal(t, current.NoticePeriodDays, profile.NoticePeriodDays)
		})
	}
}

func TestUpdateProfilePreservesIdentitiesAndDoesNotMutateCommand(t *testing.T) {
	entries := []models.EducationEntry{
		{CareerEntry: models.CareerEntry{
			ID: uuid.New(), StartMonth: profileTestPointer(" \t2024-01\n "), EndMonth: profileTestPointer(" 2026-12 "),
		}, Institution: profileTestPointer("  Synthetic School  ")},
		{CareerEntry: models.CareerEntry{ID: uuid.Nil}},
	}
	expected := models.ProfileDetails{Education: []models.EducationEntry{
		{CareerEntry: models.CareerEntry{
			ID: entries[0].ID, EvidenceIDs: []uuid.UUID{}, StartMonth: profileTestPointer("2024-01"), EndMonth: profileTestPointer("2026-12"),
		}, Institution: profileTestPointer("Synthetic School")},
		{CareerEntry: models.CareerEntry{ID: uuid.Nil, EvidenceIDs: []uuid.UUID{}}},
	}}
	repo, mock := newProfileMock(t)
	expectProfileOwner(mock)
	mock.ExpectQuery(`SELECT .* FROM users`).WithArgs(17).WillReturnRows(profileTestRows(t, models.ProfileDetails{}))
	mock.ExpectQuery(`UPDATE users SET`).WithArgs(profileWriteArgs(expected)...).
		WillReturnRows(profileTestRows(t, expected))
	mock.ExpectCommit()

	profile, err := repo.UpdateProfile(t.Context(), 17, models.ProfileUpdate{Education: profileTestSupplied(entries)})
	require.NoError(t, err)
	assert.Equal(t, expected.Education, profile.Education)
	assert.Equal(t, "  Synthetic School  ", *entries[0].Institution)
	assert.Equal(t, " \t2024-01\n ", *entries[0].StartMonth)
	assert.Equal(t, " 2026-12 ", *entries[0].EndMonth)
	assert.Nil(t, entries[0].EvidenceIDs)
	assert.Equal(t, uuid.Nil, entries[1].ID)
}

func TestUpdateProfileRejectsNullCollectionsButAcceptsEmptyReplacements(t *testing.T) {
	tests := []struct {
		name  string
		null  models.ProfileUpdate
		empty models.ProfileUpdate
	}{
		{"profile_links", models.ProfileUpdate{ProfileLinks: profileTestSupplied[[]string](nil)}, models.ProfileUpdate{ProfileLinks: profileTestSupplied([]string{})}},
		{"desired_role_titles", models.ProfileUpdate{DesiredRoleTitles: profileTestSupplied[[]string](nil)}, models.ProfileUpdate{DesiredRoleTitles: profileTestSupplied([]string{})}},
		{"employment_types", models.ProfileUpdate{EmploymentTypes: profileTestSupplied[[]models.ProfileEmploymentType](nil)}, models.ProfileUpdate{EmploymentTypes: profileTestSupplied([]models.ProfileEmploymentType{})}},
		{"work_arrangements", models.ProfileUpdate{WorkArrangements: profileTestSupplied[[]models.WorkArrangement](nil)}, models.ProfileUpdate{WorkArrangements: profileTestSupplied([]models.WorkArrangement{})}},
		{"preferred_work_locations", models.ProfileUpdate{PreferredWorkLocations: profileTestSupplied[[]string](nil)}, models.ProfileUpdate{PreferredWorkLocations: profileTestSupplied([]string{})}},
		{"relocation_destinations", models.ProfileUpdate{RelocationDestinations: profileTestSupplied[[]string](nil)}, models.ProfileUpdate{RelocationDestinations: profileTestSupplied([]string{})}},
		{"skills", models.ProfileUpdate{Skills: profileTestSupplied[[]string](nil)}, models.ProfileUpdate{Skills: profileTestSupplied([]string{})}},
		{"employment_history", models.ProfileUpdate{EmploymentHistory: profileTestSupplied[[]models.EmploymentEntry](nil)}, models.ProfileUpdate{EmploymentHistory: profileTestSupplied([]models.EmploymentEntry{})}},
		{"education", models.ProfileUpdate{Education: profileTestSupplied[[]models.EducationEntry](nil)}, models.ProfileUpdate{Education: profileTestSupplied([]models.EducationEntry{})}},
		{"languages", models.ProfileUpdate{Languages: profileTestSupplied[[]models.LanguageEntry](nil)}, models.ProfileUpdate{Languages: profileTestSupplied([]models.LanguageEntry{})}},
		{"work_authorizations", models.ProfileUpdate{WorkAuthorizations: profileTestSupplied[[]models.WorkAuthorization](nil)}, models.ProfileUpdate{WorkAuthorizations: profileTestSupplied([]models.WorkAuthorization{})}},
		{"compensation_expectations", models.ProfileUpdate{CompensationExpectations: profileTestSupplied[[]models.CompensationExpectation](nil)}, models.ProfileUpdate{CompensationExpectations: profileTestSupplied([]models.CompensationExpectation{})}},
		{"resumes", models.ProfileUpdate{Resumes: profileTestSupplied[[]models.ResumeEntry](nil)}, models.ProfileUpdate{Resumes: profileTestSupplied([]models.ResumeEntry{})}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			repo, mock := newProfileMock(t)
			expectProfileOwner(mock)
			mock.ExpectQuery(`SELECT .* FROM users`).WithArgs(17).WillReturnRows(profileTestRows(t, models.ProfileDetails{}))
			mock.ExpectRollback()

			profile, err := repo.UpdateProfile(t.Context(), 17, test.null)
			require.ErrorIs(t, err, repositories.ErrInvalidProfile)
			assert.Nil(t, profile)

			expectProfileOwner(mock)
			mock.ExpectQuery(`SELECT .* FROM users`).WithArgs(17).WillReturnRows(profileTestRows(t, models.ProfileDetails{}))
			mock.ExpectQuery(`UPDATE users SET`).WithArgs(profileWriteArgs(models.ProfileDetails{})...).
				WillReturnRows(profileTestRows(t, models.ProfileDetails{}))
			mock.ExpectCommit()

			profile, err = repo.UpdateProfile(t.Context(), 17, test.empty)
			require.NoError(t, err)
			require.NotNil(t, profile)
		})
	}
}

func TestGetProfileRejectsStoredNullCollections(t *testing.T) {
	columns := []string{
		"profile_links", "employment_history", "education", "languages",
		"work_authorizations", "compensation_expectations", "resumes",
	}
	for columnIndex, column := range columns {
		for _, invalid := range []struct {
			name  string
			value driver.Value
		}{
			{"SQL null", nil}, {"JSON null", "null"}, {"whitespace JSON null", " \nnull\t"},
		} {
			t.Run(column+"/"+invalid.name, func(t *testing.T) {
				repo, mock := newProfileMock(t)
				expectProfileOwner(mock)

				values := make([]driver.Value, len(columns))
				for index := range values {
					values[index] = "[]"
				}

				values[columnIndex] = invalid.value
				mock.ExpectQuery(`SELECT .* FROM users`).WithArgs(17).
					WillReturnRows(sqlmock.NewRows(columns).AddRow(values...))
				mock.ExpectRollback()

				profile, err := repo.GetProfile(t.Context(), 17)
				require.ErrorIs(t, err, repositories.ErrInvalidProfile)
				assert.Nil(t, profile)
			})
		}
	}
}

func TestUpdateProfileCountryCodesMatchPythonSource(t *testing.T) {
	// These codes are explicitly present in the current Python COUNTRY_CODES
	// literal; country groups, UK aliases, and non-ISO codes are absent.
	for _, country := range []string{"UA", "GB", "IQ", "IR", "KP", "KZ", "PN", "EU", "UK", "XK", "ZZ"} {
		t.Run(country, func(t *testing.T) {
			repo, mock := newProfileMock(t)
			expectProfileOwner(mock)
			mock.ExpectQuery(`SELECT .* FROM users`).WithArgs(17).WillReturnRows(profileTestRows(t, models.ProfileDetails{}))

			valid := country != "EU" && country != "UK" && country != "XK" && country != "ZZ"
			expected := models.ProfileDetails{ResidenceCountry: &country}

			if valid {
				mock.ExpectQuery(`UPDATE users SET`).WithArgs(profileWriteArgs(expected)...).
					WillReturnRows(profileTestRows(t, expected))
				mock.ExpectCommit()
			} else {
				mock.ExpectRollback()
			}

			profile, err := repo.UpdateProfile(t.Context(), 17, models.ProfileUpdate{ResidenceCountry: profileTestSupplied(&country)})
			if !valid {
				require.ErrorIs(t, err, repositories.ErrInvalidProfile)
				assert.Nil(t, profile)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, &country, profile.ResidenceCountry)
		})
	}
}

func TestUpdateProfileRejectsInvalidMergedStateBeforeWrite(t *testing.T) {
	resumeID := uuid.New()
	entryID := uuid.New()
	base := models.ProfileDetails{
		Resumes:         []models.ResumeEntry{{ID: resumeID, Label: "CV", URL: "https://example.com/cv"}},
		DefaultResumeID: &resumeID,
	}

	tests := []struct {
		name   string
		update models.ProfileUpdate
	}{
		{"empty", models.ProfileUpdate{}},
		{"dangling default resume", models.ProfileUpdate{Resumes: profileTestSupplied([]models.ResumeEntry{})}},
		{"from date missing date", models.ProfileUpdate{Availability: profileTestSupplied(profileTestPointer(models.AvailabilityFromDate))}},
		{"date without availability", models.ProfileUpdate{EarliestStartDate: profileTestSupplied(profileTestPointer("2030-01-01"))}},
		{"immediate with date", models.ProfileUpdate{
			Availability:      profileTestSupplied(profileTestPointer(models.AvailabilityImmediately)),
			EarliestStartDate: profileTestSupplied(profileTestPointer("2030-01-01")),
		}},
		{"duplicate records", models.ProfileUpdate{Education: profileTestSupplied([]models.EducationEntry{
			{CareerEntry: models.CareerEntry{ID: entryID}}, {CareerEntry: models.CareerEntry{ID: entryID}},
		})}},
		{"duplicate links", models.ProfileUpdate{Education: profileTestSupplied([]models.EducationEntry{
			{CareerEntry: models.CareerEntry{ID: entryID, EvidenceIDs: []uuid.UUID{entryID, entryID}}},
		})}},
		{"duplicate countries", models.ProfileUpdate{WorkAuthorizations: profileTestSupplied([]models.WorkAuthorization{
			{ID: uuid.New(), Country: "UA"}, {ID: uuid.New(), Country: "UA"},
		})}},
		{"bad career dates", models.ProfileUpdate{Education: profileTestSupplied([]models.EducationEntry{
			{CareerEntry: models.CareerEntry{ID: entryID, StartMonth: profileTestPointer("2026-12"), EndMonth: profileTestPointer("2026-01")}},
		})}},
		{"invalid email", models.ProfileUpdate{Email: profileTestSupplied(profileTestPointer("not-email"))}},
		{"invalid timezone", models.ProfileUpdate{Timezone: profileTestSupplied(profileTestPointer("Not/A/Zone"))}},
		{"negative notice", models.ProfileUpdate{NoticePeriodDays: profileTestSupplied(profileTestPointer(-1))}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			repo, mock := newProfileMock(t)
			expectProfileOwner(mock)
			mock.ExpectQuery(`SELECT .* FROM users`).WithArgs(17).WillReturnRows(profileTestRows(t, base))
			mock.ExpectRollback()

			profile, err := repo.UpdateProfile(t.Context(), 17, test.update)
			require.ErrorIs(t, err, repositories.ErrInvalidProfile)
			assert.Nil(t, profile)
		})
	}
}

func TestUpdateProfileChecksAllDistinctEvidenceIncludingUnchangedEntries(t *testing.T) {
	evidenceID := uuid.New()
	base := models.ProfileDetails{
		EmploymentHistory: []models.EmploymentEntry{{CareerEntry: models.CareerEntry{ID: uuid.New(), EvidenceIDs: []uuid.UUID{evidenceID}}}},
		Education:         []models.EducationEntry{{CareerEntry: models.CareerEntry{ID: uuid.New(), EvidenceIDs: []uuid.UUID{evidenceID}}}},
	}

	for _, count := range []int{0, 1} {
		t.Run("ownership", func(t *testing.T) {
			repo, mock := newProfileMock(t)
			expectProfileOwner(mock)
			mock.ExpectQuery(`SELECT .* FROM users`).WithArgs(17).WillReturnRows(profileTestRows(t, base))
			mock.ExpectQuery(`SELECT count\(\*\) FROM evidence WHERE user_id = \$1 AND id = ANY\(\$2::uuid\[\]\)`).
				WithArgs(17, pq.Array([]uuid.UUID{evidenceID})).
				WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(count))

			expected := base
			expected.Name = profileTestPointer("Updated")

			if count == 0 {
				mock.ExpectRollback()
			} else {
				mock.ExpectQuery(`UPDATE users SET`).WithArgs(profileWriteArgs(expected)...).
					WillReturnRows(profileTestRows(t, expected))
				mock.ExpectCommit()
			}

			profile, err := repo.UpdateProfile(t.Context(), 17, models.ProfileUpdate{
				Name: profileTestSupplied(profileTestPointer("Updated")),
			})
			if count == 0 {
				require.ErrorIs(t, err, repositories.ErrProfileEvidenceNotFound)
				assert.Nil(t, profile)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, base.Education, profile.Education)
			assert.Equal(t, base.EmploymentHistory, profile.EmploymentHistory)
		})
	}
}

func TestUpdateProfileOwnershipQueryFailureRollsBack(t *testing.T) {
	repo, mock := newProfileMock(t)
	failure := errors.New("ownership query failed")
	current := models.ProfileDetails{Education: []models.EducationEntry{{
		CareerEntry: models.CareerEntry{ID: uuid.New(), EvidenceIDs: []uuid.UUID{uuid.New()}},
	}}}

	expectProfileOwner(mock)
	mock.ExpectQuery(`SELECT .* FROM users`).WithArgs(17).WillReturnRows(profileTestRows(t, current))
	mock.ExpectQuery(`SELECT count\(\*\) FROM evidence`).WillReturnError(failure)
	mock.ExpectRollback()

	profile, err := repo.UpdateProfile(t.Context(), 17, models.ProfileUpdate{Name: profileTestSupplied(profileTestPointer("New"))})
	require.ErrorIs(t, err, failure)
	assert.Nil(t, profile)
}

func TestProfileReadAndWriteFailuresRollback(t *testing.T) {
	failure := errors.New("database unavailable")

	for _, stage := range []string{"read", "write", "decode", "commit"} {
		t.Run(stage, func(t *testing.T) {
			repo, mock := newProfileMock(t)
			expectProfileOwner(mock)

			read := mock.ExpectQuery(`SELECT .* FROM users`).WithArgs(17)
			if stage == "read" {
				read.WillReturnError(sql.ErrNoRows)
			} else {
				read.WillReturnRows(profileTestRows(t, models.ProfileDetails{}))

				write := mock.ExpectQuery(`UPDATE users SET`)

				switch stage {
				case "write":
					write.WillReturnError(failure)
				case "decode":
					write.WillReturnRows(sqlmock.NewRows([]string{"id", "education"}).AddRow(17, "not-json"))
				case "commit":
					write.WillReturnRows(profileTestRows(t, models.ProfileDetails{}))
				}
			}

			if stage == "commit" {
				mock.ExpectCommit().WillReturnError(failure)
			} else {
				mock.ExpectRollback()
			}

			profile, err := repo.UpdateProfile(t.Context(), 17, models.ProfileUpdate{
				Name: profileTestSupplied(profileTestPointer("Update")),
			})
			require.Error(t, err)
			assert.Nil(t, profile)

			if stage == "read" {
				assert.ErrorIs(t, err, repositories.ErrProfileNotFound)
			}

			if stage == "write" || stage == "commit" {
				assert.ErrorIs(t, err, failure)
			}
		})
	}
}
