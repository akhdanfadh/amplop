package account

import "amplop/internal/identity/util/passwordhash"

// SetUnknownHash replaces the hash an unknown email is checked against, so
// that an external test can tell the check ran.
func (s *Service) SetUnknownHash(hash passwordhash.Hash) { s.unknownHash = hash }
