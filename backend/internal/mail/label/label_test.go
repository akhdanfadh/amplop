package label

import (
	"strings"
	"testing"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The tests' labels: Work, Projects inside it, and Home, which the tests
// list, and Taxes, which they leave out.
var (
	idWork     = uuid.MustParse("00000000-0000-4000-8000-000000000001")
	idProjects = uuid.MustParse("00000000-0000-4000-8000-000000000002")
	idHome     = uuid.MustParse("00000000-0000-4000-8000-000000000003")
	idTaxes    = uuid.MustParse("00000000-0000-4000-8000-000000000004")
)

// A name is refused when it is white space alone, Unicode's included, or
// longer than MaxNameLength characters, not bytes.
func TestValidateName(t *testing.T) {
	for name, c := range map[string]struct {
		name string
		want error
	}{
		"a name":             {"Receipts", nil},
		"empty":              {"", ErrNameBlank},
		"spaces and tabs":    {" \t", ErrNameBlank},
		"a no-break space":   {"\u00a0", ErrNameBlank},
		"at the limit":       {strings.Repeat("é", MaxNameLength), nil},
		"one past the limit": {strings.Repeat("é", MaxNameLength+1), ErrNameTooLong},
	} {
		t.Run(name, func(t *testing.T) {
			assert.ErrorIs(t, ValidateName(c.name), c.want)
		})
	}
}

// A parent is one of the account's labels, never the label itself or one
// inside it; none is the top.
func TestParentProviderID(t *testing.T) {
	labels := []Label{
		{ID: idWork, ProviderID: "work"},
		{ID: idProjects, ProviderID: "projects", Parent: idWork},
		{ID: idHome, ProviderID: "home"},
	}
	for name, c := range map[string]struct {
		parent, self uuid.UUID
		want         string
		err          error
	}{
		"the top":                {uuid.Nil(), idWork, "", nil},
		"a label for a new one":  {idWork, uuid.Nil(), "work", nil},
		"a sibling":              {idHome, idWork, "home", nil},
		"a label inside another": {idProjects, idHome, "projects", nil},
		"itself":                 {idWork, idWork, "", ErrInvalidParent},
		"one inside it":          {idProjects, idWork, "", ErrInvalidParent},
		"not among the labels":   {idTaxes, idWork, "", ErrInvalidParent},
	} {
		t.Run(name, func(t *testing.T) {
			providerID, err := parentProviderID(labels, c.parent, c.self)

			require.ErrorIs(t, err, c.err)
			assert.Equal(t, c.want, providerID)
		})
	}
}

// The labels inside one are found at any depth, each before those inside
// it, and a stored loop ends.
func TestInside(t *testing.T) {
	idReports := uuid.MustParse("00000000-0000-4000-8000-000000000005")
	tree := []Label{
		{ID: idWork},
		{ID: idProjects, Parent: idWork},
		{ID: idReports, Parent: idProjects},
		{ID: idHome},
	}
	loop := []Label{{ID: idWork, Parent: idProjects}, {ID: idProjects, Parent: idWork}}
	for name, c := range map[string]struct {
		labels []Label
		id     uuid.UUID
		want   []uuid.UUID
	}{
		"at any depth":  {tree, idWork, []uuid.UUID{idProjects, idReports}},
		"one level":     {tree, idProjects, []uuid.UUID{idReports}},
		"none":          {tree, idHome, nil},
		"a stored loop": {loop, idWork, []uuid.UUID{idProjects}},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, c.want, inside(c.labels, c.id))
		})
	}
}
