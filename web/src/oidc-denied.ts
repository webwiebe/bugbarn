// The text and links of the card shown when the OIDC callback refuses a sign-in.

type DeniedLink = { label: string; href: string };
type DeniedRuntime = { loginURL?: string; switchAccountURL?: string; endSessionURL?: string };

const wrongOrganization = "wrong_organization";
const accessDenied = "access_denied";

// Failures that leave the user with nothing but a fresh sign-in. Any code the
// server does not send (and any text a URL carries) gets the general message.
const retryMessages: Record<string, string> = {
  expired: "Your sign-in took too long or was opened twice. Sign in again to continue.",
  failed: "Sign-in did not complete. Sign in again to continue.",
  unavailable: "Sign-in is not available right now. Try again in a moment.",
};
const generalMessage = "Sign-in did not complete. Sign in again to continue.";

export function oidcDeniedMessage(code: string, identity: string): string {
  const who = identity ? ` as ${identity}` : "";
  if (code === wrongOrganization) {
    return `You're signed in to IAMBarn${who} in a different organization than this BugBarn belongs to. Switch to your home organization in IAMBarn, then sign in again.`;
  }
  if (code === accessDenied) {
    return `You're signed in to IAMBarn${who}, but that account doesn't have access to BugBarn.`;
  }
  return Object.prototype.hasOwnProperty.call(retryMessages, code) ? retryMessages[code] : generalMessage;
}

function switchOrganizationLinks(iambarnURL: string, loginURL: string | undefined): DeniedLink[] {
  const links: DeniedLink[] = [];
  if (iambarnURL) links.push({ label: "Open IAMBarn", href: iambarnURL });
  if (loginURL) links.push({ label: "Sign in again", href: loginURL });
  return links;
}

function signOutHref(endSessionURL: string, origin: string): string {
  const sep = endSessionURL.includes("?") ? "&" : "?";
  return `${endSessionURL}${sep}post_logout_redirect_uri=${encodeURIComponent(`${origin}/`)}`;
}

export function oidcDeniedLinks(
  code: string,
  runtime: DeniedRuntime | undefined,
  iambarnURL: string,
  origin: string,
): DeniedLink[] {
  if (code !== wrongOrganization && code !== accessDenied) {
    return runtime?.loginURL ? [{ label: "Sign in again", href: runtime.loginURL }] : [];
  }
  const links = code === wrongOrganization ? switchOrganizationLinks(iambarnURL, runtime?.loginURL) : [];
  const account = runtime?.switchAccountURL ?? runtime?.loginURL;
  if (account) links.push({ label: "Switch account", href: account });
  if (runtime?.endSessionURL) {
    links.push({ label: "Sign out of IAMBarn", href: signOutHref(runtime.endSessionURL, origin) });
  }
  return links;
}
