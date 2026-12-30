package main

import (
	kxerr "github.com/kerynex/kerynex-proto/errors"
)

// userFriendlyError maps known kxerr error codes to user-friendly messages.
// Falls back to a generic message for unrecognized errors.
func userFriendlyError(err error) string {
	switch {
	// Agent errors.
	case kxerr.Is(err, kxerr.ErrAgentUsernameTaken):
		return "This username is already taken. Please choose a different one."
	case kxerr.Is(err, kxerr.ErrAgentNotFound):
		return "Agent not found. Please check the username."
	case kxerr.Is(err, kxerr.ErrAgentDeleted):
		return "This agent has been deleted."
	case kxerr.Is(err, kxerr.ErrNotAgentCreator):
		return "You do not have permission to manage this agent."
	case kxerr.Is(err, kxerr.ErrAgentrootAlreadyExists):
		return "The agentroot account already exists."
	case kxerr.Is(err, kxerr.ErrCommandsLimitExceeded):
		return "Command limit reached. Remove some commands first."

	// User errors (surface when creating agents).
	case kxerr.Is(err, kxerr.ErrUsernameReserved):
		return "This username is reserved. Please choose a different one."
	case kxerr.Is(err, kxerr.ErrInvalidUsernameFormat):
		return "Invalid username format. Use only alphanumeric characters and underscores."

	// Webhook / delivery errors.
	case kxerr.Is(err, kxerr.ErrWebhookVerificationFailed):
		return "Webhook verification failed. Please check the URL and try again."
	case kxerr.Is(err, kxerr.ErrInvalidDeliveryConfig):
		return "Invalid delivery configuration."
	case kxerr.Is(err, kxerr.ErrDeliveryModeMismatch):
		return "Delivery mode mismatch. Please check the agent's current delivery mode."

	// Mini App errors.
	case kxerr.Is(err, kxerr.ErrMiniAppNotEnabled):
		return "Mini App is not enabled for this agent."
	case kxerr.Is(err, kxerr.ErrInvalidMiniAppURL):
		return "Invalid Mini App URL."
	case kxerr.Is(err, kxerr.ErrMiniAppAccessDenied):
		return "Mini App access denied."

	default:
		return "An unexpected error occurred. Please try again."
	}
}
