// Shared UI state between modules.
export const state = {
  selectedChat: null,
  chatType: "",
  conversations: [],
  messages: [],
  contacts: [], // cached /api/contacts for author names
  contactNames: new Map(), // uuid/number -> display name
  loadingOlder: false,
  atBottom: true,
  filterText: "",
  draftTimer: null,
  typingChat: null,
  typingAuthor: "",
  typingTimer: null,
  typingLastSent: 0,
  typingActive: false,
  pendingAttachments: [], // {file, url} pending upload before sending
  replyQuote: null, // {author, id, text} quoted message for the next send
  ownUUID: "",
  notificationsEnabled: false,
};
