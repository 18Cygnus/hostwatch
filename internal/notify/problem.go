package notify

import (
	"cmp"
	"errors"
	"fmt"

	"github.com/18cygnus/hostwatch/internal/netguard"
)

var sentences = map[netguard.Code]string{
	netguard.Timeout:           "no answer within 10 seconds",
	netguard.DNSFailed:         "the server name could not be looked up",
	netguard.ConnectFailed:     "could not connect",
	netguard.TLSFailed:         "the secure connection failed",
	netguard.HTTP3xx:           "the address redirects elsewhere",
	netguard.HTTP4xx:           "the service refused it",
	netguard.HTTP5xx:           "the service had an error",
	netguard.BlockedTarget:     "the hub does not connect to this address",
	noTopic:                    "the topic does not exist, check the Topic ID",
	"telegram_not_in_chat":     "the bot is not in this chat, check the Chat ID or add the bot to it",
	"telegram_no_rights":       "the bot may not send here, allow it to send messages in this chat",
	"telegram_topic_closed":    "the topic is closed, reopen it or change the Topic ID",
	"telegram_chat_restricted": "this chat is restricted, so the bot cannot post in it",
	"telegram_no_text":         "this chat does not allow text messages, allow them for the bot",
	"telegram_banned":          "the bot is banned from this chat, unban it and add it again",
}

var refusedForNow = map[int]string{408: "the service timed out", 429: "the service is getting too many messages"}

func explain(failure error) string {
	failed := &netguard.Error{}
	errors.As(failure, &failed)
	said := cmp.Or(refusedForNow[failed.Status], sentences[failed.Code], "the message was not sent")
	if failed.Status != 0 {
		if failed.Code == netguard.ConnectFailed {
			said = "the answer made no sense"
		}
		said += fmt.Sprintf(" (HTTP %d)", failed.Status)
	}
	return said
}

func failureLine(kind Event, channel, reason string, failure error, retry string) string {
	if failure != nil {
		reason = explain(failure)
	}
	next := "Gave up."
	if retry != "" {
		next = "Trying again in " + retry + "."
	}
	noun := cmp.Or(nouns[kind], "Notification")
	if kind == Digest {
		noun = "Quiet hours digest"
	}
	return fmt.Sprintf("%s to %s failed: %s. %s", noun, channel, reason, next)
}
