import type { Role, Session } from "../api/types";

const rank = (role: Role): number => {
  switch (role) {
    case "viewer": return 1;
    case "operator": return 2;
    case "admin": return 3;
  }
};
/** Cosmetic only — the server re-enforces every role (SEC-AUTHZ-12). */
export const can = (s: Session, min: Role) => rank(s.role) >= rank(min);
