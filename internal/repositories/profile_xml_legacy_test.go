package repositories_test

import (
	"os"
	"path/filepath"
	"testing"

	"dorker/internal/repositories"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const syntheticLegacyProfileXML = `<profile>
  <search_parameters><preferences>Remote work only.</preferences></search_parameters>
  <cv>
    <summary>Candidate in Ukraine</summary>
    <hard_skills><skill>Python</skill><skill>Go</skill></hard_skills>
    <education>Software engineering studies</education>
    <experience><job company="selected">Relevant Python experience</job></experience>
  </cv>
  <projects><project name="python">Python experience</project></projects>
  <cover_letters>
    <letter id="backend">Backend letter example</letter>
    <letter id="infra">Infrastructure letter example</letter>
  </cover_letters>
  <dossier><section question_id="1">An example of solving a difficult problem</section></dossier>
  <coursework>
    <academic_course code="UNSELECTED">Irrelevant academic course</academic_course>
    <academic_course id="SYSTEMS">Systems engineering course</academic_course>
  </coursework>
</profile>`

func TestLegacyXMLProfileRepositoryParsesSyntheticProfile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profile.xml")
	require.NoError(t, os.WriteFile(path, []byte(syntheticLegacyProfileXML), 0o600))

	repo, err := repositories.NewLegacyXMLProfileRepository(path, repositoryLogger(t))
	require.NoError(t, err)

	assert.Equal(t, syntheticLegacyProfileXML, repo.FullDump())

	cv, err := repo.GetCV()
	require.NoError(t, err)
	assert.Equal(t, "profile.cv", cv.ID)
	assert.Contains(t, cv.Text, "Candidate in Ukraine")
	assert.Contains(t, cv.Text, "Python\nGo")

	prefs, err := repo.GetPreferences()
	require.NoError(t, err)
	assert.Equal(t, "profile.search_preferences", prefs.ID)
	assert.Equal(t, "Remote work only.", prefs.Text)

	skills, err := repo.GetSkills()
	require.NoError(t, err)
	assert.Equal(t, "profile.cv.hard_skills", skills.ID)
	assert.Equal(t, "Python\nGo", skills.Text)

	edu, err := repo.GetEdu()
	require.NoError(t, err)
	assert.Equal(t, "profile.cv.education", edu.ID)
	assert.Equal(t, "Software engineering studies", edu.Text)

	exp := repo.GetExperience()
	require.Len(t, exp, 1)
	assert.Equal(t, "profile.cv.experience.job.selected", exp[0].ID)
	assert.Equal(t, "Relevant Python experience", exp[0].Text)

	projects := repo.GetProjects()
	require.Len(t, projects, 1)
	assert.Equal(t, "profile.projects.project.python", projects[0].ID)
	assert.Equal(t, "Python experience", projects[0].Text)

	letters := repo.GetCoverLetterExamples()
	require.Len(t, letters, 2)
	assert.Equal(t, "profile.cover_letters.letter.backend", letters[0].ID)
	assert.Equal(t, "profile.cover_letters.letter.infra", letters[1].ID)

	dossier := repo.GetDossier()
	require.Len(t, dossier, 1)
	assert.Equal(t, "profile.dossier.section.1", dossier[0].ID)

	courses := repo.GetCoursework()
	require.Len(t, courses, 2)
	assert.Equal(t, "profile.coursework.academic_course.UNSELECTED", courses[0].ID)
	assert.Equal(t, "profile.coursework.academic_course.SYSTEMS", courses[1].ID)

	all := repo.GetMaterials()
	require.Len(t, all, 7)

	material, err := repo.GetMaterial("profile.projects.project.python")
	require.NoError(t, err)
	assert.Equal(t, "Python experience", material.Text)

	// Verify callers receive independent copies.
	all[0].Text = "mutated"
	fresh, err := repo.GetMaterial(all[0].ID)
	require.NoError(t, err)
	assert.NotEqual(t, "mutated", fresh.Text)
}

func TestLegacyXMLProfileRepositoryErrors(t *testing.T) {
	_, err := repositories.NewLegacyXMLProfileRepository("", repositoryLogger(t))
	require.ErrorIs(t, err, repositories.ErrEmptyLegacyProfilePath)

	_, err = repositories.NewLegacyXMLProfileRepository(filepath.Join(t.TempDir(), "missing.xml"), repositoryLogger(t))
	require.ErrorIs(t, err, os.ErrNotExist)

	_, err = repositories.NewLegacyXMLProfileRepositoryFromBytes([]byte("<not_profile/>"), repositoryLogger(t))
	require.ErrorIs(t, err, repositories.ErrInvalidLegacyProfileXML)

	_, err = repositories.NewLegacyXMLProfileRepositoryFromBytes([]byte(`<profile><projects><project>missing name</project></projects></profile>`), repositoryLogger(t))
	require.ErrorIs(t, err, repositories.ErrInvalidLegacyProfileXML)

	_, err = repositories.NewLegacyXMLProfileRepositoryFromBytes([]byte(`<profile><projects><project name="dup">A</project><project name="dup">B</project></projects></profile>`), repositoryLogger(t))
	require.ErrorIs(t, err, repositories.ErrInvalidLegacyProfileXML)

	repo, err := repositories.NewLegacyXMLProfileRepositoryFromBytes([]byte(`<profile></profile>`), repositoryLogger(t))
	require.NoError(t, err)

	_, err = repo.GetCV()
	require.ErrorIs(t, err, repositories.ErrInvalidLegacyProfileXML)

	_, err = repo.GetPreferences()
	require.ErrorIs(t, err, repositories.ErrInvalidLegacyProfileXML)

	_, err = repo.GetSkills()
	require.ErrorIs(t, err, repositories.ErrInvalidLegacyProfileXML)

	_, err = repo.GetEdu()
	require.ErrorIs(t, err, repositories.ErrInvalidLegacyProfileXML)

	_, err = repo.GetMaterial("missing.id")
	require.ErrorIs(t, err, repositories.ErrLegacyMaterialNotFound)
}

func TestLegacyXMLProfileRepositoryAcceptsLooseMarkdownBlocks(t *testing.T) {
	for _, tc := range []struct {
		name   string
		source string
		text   string
		id     string
	}{
		{
			name: "bare ampersands in Markdown and attributes",
			source: `<profile><projects><project name="R&D">
# R&D
Built APIs & tools.
[Example](https://example.com/?a=1&b=2)
</project></projects></profile>`,
			text: "# R&D\nBuilt APIs & tools.\n[Example](https://example.com/?a=1&b=2)",
			id:   "R&D",
		},
		{
			name:   "unquoted attribute",
			source: `<profile><projects><project name=backend>APIs & tools</project></projects></profile>`,
			text:   "APIs & tools",
			id:     "backend",
		},
		{
			name:   "mismatched nested closing tags",
			source: `<profile><projects><project name="R&D"><summary>APIs & tools</project></projects></profile>`,
			text:   "APIs & tools",
			id:     "R&D",
		},
		{
			name:   "known and unknown entities",
			source: `<profile><projects><project name="R&D">Research &amp; development &mdash; &custom;</project></projects></profile>`,
			text:   "Research & development — &custom;",
			id:     "R&D",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, err := repositories.NewLegacyXMLProfileRepositoryFromBytes([]byte(tc.source), repositoryLogger(t))
			require.NoError(t, err)
			assert.Equal(t, tc.source, repo.FullDump())

			materials := repo.GetProjects()
			require.Len(t, materials, 1)
			assert.Equal(t, "profile.projects.project."+tc.id, materials[0].ID)
			assert.Equal(t, tc.text, materials[0].Text)

			indexed, err := repo.GetMaterial(materials[0].ID)
			require.NoError(t, err)
			assert.Equal(t, materials[0], indexed)
		})
	}
}
