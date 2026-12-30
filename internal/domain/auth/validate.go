package auth

import (
	"net/mail"

	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	"github.com/nyaruka/phonenumbers"

	kxerr "github.com/kerynex/kerynex-proto/errors"
)

// ValidateIdentity validates the format of an identity value based on its type.
// Phone numbers must be in E.164 format (e.g. +12025550101).
func ValidateIdentity(identityType apiv1.IdentityType, value string) error {
	switch identityType {
	case apiv1.IdentityType_IDENTITY_TYPE_EMAIL:
		return validateEmail(value)
	case apiv1.IdentityType_IDENTITY_TYPE_PHONE:
		return validatePhone(value)
	default:
		return nil
	}
}

func validateEmail(value string) error {
	// Only a bare mailbox is an identity. Display names and comments must
	// not create additional budget buckets for the same delivery address.
	addr, err := mail.ParseAddress(value)
	if err != nil || addr.Address != value {
		return kxerr.ErrInvalidEmail
	}
	return nil
}

func validatePhone(value string) error {
	num, err := phonenumbers.Parse(value, "")
	if err != nil {
		return kxerr.ErrInvalidPhone
	}
	if !phonenumbers.IsValidNumber(num) {
		return kxerr.ErrInvalidPhone
	}
	return nil
}
