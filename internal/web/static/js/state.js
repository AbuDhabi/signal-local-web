// What several modules need to know.
export const state = {
  chat: null, // id of the open chat
  details: null, // its /api/chat-details, null while loading
  conversations: [],
  people: [], // /api/contacts
  names: new Map(), // person id or phone number -> name
  status: {}, // /api/status
};

export const isSelf = (id) => Boolean(id) && (id === state.status.ownUuid || id === state.status.account);

export function personName(id) {
  if (isSelf(id)) return "You";
  return state.names.get(id) || (String(id).startsWith("+") ? id : "Unknown");
}

export const conversation = (chatID) => state.conversations.find((c) => c.chat_id === chatID);

export function setting(name, value) {
  try {
    if (value === undefined) return localStorage.getItem(name);
    localStorage.setItem(name, value);
  } catch (e) { /* no storage: settings last until the page is closed */ }
  return value === undefined ? null : value;
}
