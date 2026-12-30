// Refuses a crafted link before a page builds any request from it.

/** Server names are DNS-1123 labels; the stricter rule for new names is in internal/naming. */
export const SERVER_NAME_PARAM = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/;

/** User ids are opaque: 32 hex characters or a UUID today. */
export const USER_ID_PARAM = /^[A-Za-z0-9_-]{1,128}$/;

export const APPROVAL_ID_PARAM = /^[0-9a-f]{24}$/;
