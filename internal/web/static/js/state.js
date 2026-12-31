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
};
