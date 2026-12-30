package model

import sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"

// MentionsUser reports an explicit mention of the recipient or all members.
func MentionsUser(body *sharedv1.MessageBody, userID int32) bool {
	var entities []*sharedv1.MessageEntity
	switch content := body.GetContent().(type) {
	case *sharedv1.MessageBody_Text:
		entities = content.Text.GetEntities()
	case *sharedv1.MessageBody_Markdown:
		entities = content.Markdown.GetEntities()
	}
	for _, entity := range entities {
		if mention := entity.GetMention(); mention != nil && (mention.IsAll || userID > 0 && mention.UserId == userID) {
			return true
		}
	}
	return false
}
