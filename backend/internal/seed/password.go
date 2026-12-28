package seed

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"amplop/internal/util/sensitive"
)

// passwordFile holds the password every made member signs in with, in the
// content folder beside [factsFile].
//
// DESIGN: It is not among the [mailFacts], which a public record quotes. It
// is plain text, for a script that signs in to read. Its mode keeps other
// users out, as that of amplop's own folder there does for the mail.
const passwordFile = "seed-password"

var errNoPassword = errors.New("the members' password is gone from the content folder (" + passwordFile + "): wipe the stack, its content folder too, and seed again")

// newPassword makes the members' password, saves it, and returns it.
func (o ownFiles) newPassword() (sensitive.Text, error) {
	password := rand.Text()
	if err := o.save(passwordFile, []byte(password)); err != nil {
		return sensitive.Text{}, fmt.Errorf("save the members' password: %w", err)
	}
	return sensitive.NewText(password), nil
}

// password returns the password [ownFiles.newPassword] saved, or
// [errNoPassword] when there is none; [Seeder.password] sees whether it is
// whole.
func (o ownFiles) password() (sensitive.Text, error) {
	raw, err := os.ReadFile(filepath.Join(o.folder, passwordFile))
	if errors.Is(err, fs.ErrNotExist) {
		return sensitive.Text{}, errNoPassword
	}
	if err != nil {
		return sensitive.Text{}, fmt.Errorf("read the members' password: %w", err)
	}
	return sensitive.NewText(string(raw)), nil
}
