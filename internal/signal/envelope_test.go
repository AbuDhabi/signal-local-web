package signal

import "testing"

// One sample of each envelope kind from the roadmap cheat sheet.
// Unknown fields must not fail parsing.
func TestParseEnvelopeTable(t *testing.T) {
	cases := []struct {
		name string
		json string
		// check runs against the parsed envelope
		check func(t *testing.T, env Envelope)
	}{
		{
			name: "dataMessage direct",
			json: `{"account":"+12025550101","envelope":{"sourceNumber":"+12025550102","sourceUuid":"22222222-2222-2222-2222-222222222222","timestamp":100,"dataMessage":{"timestamp":100,"message":"hi","expiresInSeconds":0,"attachments":[{"id":"a1","contentType":"image/png","filename":"x.png","size":10,"width":2,"height":3,"isVoiceNote":false}],"mentions":[{"uuid":"33333333-3333-3333-3333-333333333333","start":0,"length":3}],"textStyles":[{"style":"BOLD","start":0,"length":2}],"unknownField":true}}}`,
			check: func(t *testing.T, env Envelope) {
				if env.DataMessage == nil || env.DataMessage.Message != "hi" || env.SourceUUID != "22222222-2222-2222-2222-222222222222" {
					t.Fatalf("bad dataMessage: %+v", env)
				}
				if len(env.DataMessage.Attachments) != 1 || env.DataMessage.Attachments[0].ID != "a1" || env.DataMessage.Attachments[0].Width == nil || *env.DataMessage.Attachments[0].Width != 2 {
					t.Fatalf("bad attachments: %+v", env.DataMessage.Attachments)
				}
				if len(env.DataMessage.Mentions) != 1 || env.DataMessage.Mentions[0].Length != 3 {
					t.Fatalf("bad mentions: %+v", env.DataMessage.Mentions)
				}
			},
		},
		{
			name: "dataMessage group",
			json: `{"envelope":{"sourceUuid":"22222222-2222-2222-2222-222222222222","timestamp":200,"dataMessage":{"timestamp":200,"message":"group hi","groupInfo":{"groupId":"Pmpi+EfPWmsxiomLe9Nx2XF9HOE483p6iKiFj65iMwI=","groupName":"Fake Group","revision":1,"type":"DELIVER"}}}}`,
			check: func(t *testing.T, env Envelope) {
				if env.DataMessage == nil || env.DataMessage.GroupInfo == nil || env.DataMessage.GroupInfo.GroupID != "Pmpi+EfPWmsxiomLe9Nx2XF9HOE483p6iKiFj65iMwI=" || env.DataMessage.GroupInfo.Type != "DELIVER" {
					t.Fatalf("bad groupInfo: %+v", env.DataMessage)
				}
			},
		},
		{
			name: "dataMessage reaction",
			json: `{"envelope":{"sourceUuid":"22222222-2222-2222-2222-222222222222","timestamp":300,"dataMessage":{"timestamp":300,"reaction":{"emoji":"❤️","targetAuthorUuid":"11111111-1111-1111-1111-111111111111","targetSentTimestamp":100,"isRemove":false}}}}`,
			check: func(t *testing.T, env Envelope) {
				if env.DataMessage == nil || env.DataMessage.Reaction == nil || env.DataMessage.Reaction.Emoji != "❤️" || env.DataMessage.Reaction.TargetSentTimestamp != 100 {
					t.Fatalf("bad reaction: %+v", env.DataMessage)
				}
			},
		},
		{
			name: "dataMessage remoteDelete",
			json: `{"envelope":{"sourceUuid":"22222222-2222-2222-2222-222222222222","timestamp":400,"dataMessage":{"timestamp":400,"remoteDelete":{"targetTimestamp":100,"timestamp":400}}}}`,
			check: func(t *testing.T, env Envelope) {
				if env.DataMessage == nil || env.DataMessage.RemoteDelete == nil || env.DataMessage.RemoteDelete.TargetTimestamp != 100 {
					t.Fatalf("bad remoteDelete: %+v", env.DataMessage)
				}
			},
		},
		{
			name: "editMessage",
			json: `{"envelope":{"sourceUuid":"22222222-2222-2222-2222-222222222222","timestamp":500,"editMessage":{"targetSentTimestamp":100,"dataMessage":{"timestamp":500,"message":"edited"}}}}`,
			check: func(t *testing.T, env Envelope) {
				if env.EditMessage == nil || env.EditMessage.TargetSentTimestamp != 100 || env.EditMessage.DataMessage == nil || env.EditMessage.DataMessage.Message != "edited" {
					t.Fatalf("bad editMessage: %+v", env)
				}
			},
		},
		{
			name: "sync sentMessage",
			json: `{"envelope":{"sourceUuid":"11111111-1111-1111-1111-111111111111","timestamp":600,"syncMessage":{"sentMessage":{"destinationUuid":"22222222-2222-2222-2222-222222222222","timestamp":600,"message":"sent from phone","groupInfo":{"groupId":"g1","type":"DELIVER"}}}}}`,
			check: func(t *testing.T, env Envelope) {
				if env.SyncMessage == nil || env.SyncMessage.SentMessage == nil || env.SyncMessage.SentMessage.DestinationUUID != "22222222-2222-2222-2222-222222222222" || env.SyncMessage.SentMessage.Message != "sent from phone" {
					t.Fatalf("bad sentMessage: %+v", env.SyncMessage)
				}
				if env.SyncMessage.SentMessage.GroupInfo == nil || env.SyncMessage.SentMessage.GroupInfo.GroupID != "g1" {
					t.Fatalf("unwrapped groupInfo missing: %+v", env.SyncMessage.SentMessage)
				}
			},
		},
		{
			name: "sync sentMessage edit",
			json: `{"envelope":{"sourceUuid":"11111111-1111-1111-1111-111111111111","timestamp":700,"syncMessage":{"sentMessage":{"destinationUuid":"22222222-2222-2222-2222-222222222222","editMessage":{"targetSentTimestamp":600,"dataMessage":{"timestamp":700,"message":"edited from phone"}}}}}}`,
			check: func(t *testing.T, env Envelope) {
				if env.SyncMessage == nil || env.SyncMessage.SentMessage == nil || env.SyncMessage.SentMessage.EditMessage == nil || env.SyncMessage.SentMessage.EditMessage.TargetSentTimestamp != 600 {
					t.Fatalf("bad sent edit: %+v", env.SyncMessage)
				}
			},
		},
		{
			name: "sync readMessages",
			json: `{"envelope":{"sourceUuid":"11111111-1111-1111-1111-111111111111","timestamp":800,"syncMessage":{"readMessages":[{"senderUuid":"22222222-2222-2222-2222-222222222222","timestamp":600}]}}}`,
			check: func(t *testing.T, env Envelope) {
				if env.SyncMessage == nil || len(env.SyncMessage.ReadMessages) != 1 || env.SyncMessage.ReadMessages[0].SenderUUID != "22222222-2222-2222-2222-222222222222" {
					t.Fatalf("bad readMessages: %+v", env.SyncMessage)
				}
			},
		},
		{
			name: "receipt",
			json: `{"envelope":{"sourceUuid":"22222222-2222-2222-2222-222222222222","timestamp":900,"receiptMessage":{"when":900,"isDelivery":true,"isRead":false,"isViewed":false,"timestamps":[100,200]}}}`,
			check: func(t *testing.T, env Envelope) {
				if env.Receipt == nil || !env.Receipt.IsDelivery || len(env.Receipt.Timestamps) != 2 {
					t.Fatalf("bad receipt: %+v", env.Receipt)
				}
			},
		},
		{
			name: "typing",
			json: `{"envelope":{"sourceUuid":"22222222-2222-2222-2222-222222222222","timestamp":1000,"typingMessage":{"action":"STARTED","timestamp":1000,"groupId":"g1"}}}`,
			check: func(t *testing.T, env Envelope) {
				if env.Typing == nil || env.Typing.Action != "STARTED" || env.Typing.GroupID != "g1" {
					t.Fatalf("bad typing: %+v", env.Typing)
				}
			},
		},
		{
			name: "unknown kind ignored",
			json: `{"envelope":{"sourceUuid":"x","timestamp":1100,"callMessage":{"id":"c1"},"storyMessage":{"id":"s1"},"weirdKind":{"foo":1}}}`,
			check: func(t *testing.T, env Envelope) {
				if env.DataMessage != nil || env.SyncMessage != nil {
					t.Fatalf("unknown kinds must not become data/sync: %+v", env)
				}
			},
		},
		{
			name: "dataMessage pollCreate",
			json: `{"envelope":{"sourceUuid":"22222222-2222-2222-2222-222222222222","timestamp":1300,"dataMessage":{"timestamp":1300,"pollCreate":{"question":"Lunch?","allowMultiple":false,"options":["pizza","salad"]}}}}`,
			check: func(t *testing.T, env Envelope) {
				if env.DataMessage == nil || env.DataMessage.PollCreate == nil || env.DataMessage.PollCreate.Question != "Lunch?" || len(env.DataMessage.PollCreate.Options) != 2 {
					t.Fatalf("bad pollCreate: %+v", env.DataMessage)
				}
			},
		},
		{
			name: "dataMessage payment",
			json: `{"envelope":{"sourceUuid":"22222222-2222-2222-2222-222222222222","timestamp":1400,"dataMessage":{"timestamp":1400,"payment":{"note":"dinner","receipt":"AA=="}}}}`,
			check: func(t *testing.T, env Envelope) {
				if env.DataMessage == nil || env.DataMessage.Payment == nil || env.DataMessage.Payment.Note != "dinner" {
					t.Fatalf("bad payment: %+v", env.DataMessage)
				}
			},
		},
		{
			name: "dataMessage adminDelete",
			json: `{"envelope":{"sourceUuid":"33333333-3333-3333-3333-333333333333","timestamp":1500,"dataMessage":{"timestamp":1500,"adminDelete":{"targetAuthorUuid":"22222222-2222-2222-2222-222222222222","targetTimestamp":100,"targetSentTimestamp":100}}}}`,
			check: func(t *testing.T, env Envelope) {
				if env.DataMessage == nil || env.DataMessage.AdminDelete == nil || env.DataMessage.AdminDelete.TargetAuthorUUID != "22222222-2222-2222-2222-222222222222" || env.DataMessage.AdminDelete.TargetTimestamp != 100 {
					t.Fatalf("bad adminDelete: %+v", env.DataMessage)
				}
			},
		},
		{
			name: "quote",
			json: `{"envelope":{"sourceUuid":"22222222-2222-2222-2222-222222222222","timestamp":1200,"dataMessage":{"timestamp":1200,"message":"reply","quote":{"id":100,"authorUuid":"11111111-1111-1111-1111-111111111111","text":"hi"}}}}`,
			check: func(t *testing.T, env Envelope) {
				if env.DataMessage == nil || env.DataMessage.Quote == nil || env.DataMessage.Quote.ID != 100 || env.DataMessage.Quote.Text != "hi" {
					t.Fatalf("bad quote: %+v", env.DataMessage)
				}
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env, ok := parseEnvelope([]string{c.json})
			if !ok {
				t.Fatalf("parse failed for %s", c.name)
			}
			c.check(t, env)
		})
	}
}

func TestParseEnvelopeRejectsMalformed(t *testing.T) {
	if _, ok := parseEnvelope([]string{`not json`}); ok {
		t.Fatal("malformed JSON must not parse")
	}
	if _, ok := parseEnvelope([]string{`{"noEnvelope":1}`}); ok {
		t.Fatal("missing envelope must not parse")
	}
}
