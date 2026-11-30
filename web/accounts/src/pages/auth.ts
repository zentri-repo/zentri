// SPDX-License-Identifier: Apache-2.0
import { html } from 'hono/html';
import type { Config } from '../config.ts';
import { AGENT_IDS, AGENT_LABELS, COUNTRY_CODES, TEAM_SIZES } from '../domain.ts';
import type { TurnstileAction } from '../turnstile.ts';
import { layout, type Html, type PageContext } from './layout.ts';

/** What a visitor typed, echoed back into a form that failed to parse. */
export type FormValues = Readonly<Record<string, string | readonly string[]>>;

export function formValues(body: Record<string, unknown>): FormValues {
  const values: Record<string, string | readonly string[]> = {};
  for (const [name, value] of Object.entries(body)) {
    if (typeof value === 'string') values[name] = value;
    else if (Array.isArray(value)) values[name] = value.filter((v) => typeof v === 'string');
  }
  return values;
}

export function fieldText(values: FormValues, name: string): string {
  const v = values[name];
  return typeof v === 'string' ? v : '';
}

export function fieldList(values: FormValues, name: string): readonly string[] {
  const v = values[name];
  if (v === undefined) return [];
  return typeof v === 'string' ? [v] : v;
}

let countryOptions: readonly { code: string; name: string }[] | null = null;

export function countries(): readonly { code: string; name: string }[] {
  if (countryOptions === null) {
    const names = new Intl.DisplayNames(['en'], { type: 'region' });
    countryOptions = COUNTRY_CODES.map((code) => ({ code, name: names.of(code) ?? code })).sort(
      (a, b) => a.name.localeCompare(b.name, 'en'),
    );
  }
  return countryOptions;
}

export function invalidNotice(invalid: readonly string[]): Html | string {
  if (invalid.length === 0) return '';
  return html`<p class="error" role="alert">Check these fields: ${invalid.join(', ')}.</p>`;
}

function turnstileWidget(config: Config, action: TurnstileAction): Html {
  return html`<div
    class="cf-turnstile"
    data-sitekey="${config.turnstileSiteKey}"
    data-action="${action}"
  ></div>`;
}

export function countrySelect(selected: string): Html {
  return html`<label
    >Country
    <select name="country" required>
      <option value="">Choose a country</option>
      ${countries().map(
        (c) =>
          html`<option value="${c.code}" ${c.code === selected ? 'selected' : ''}>
            ${c.name}
          </option>`,
      )}
    </select></label
  >`;
}

export function agentChoices(selected: readonly string[]): Html {
  return html`<fieldset>
    <legend>Agents you use</legend>
    ${AGENT_IDS.map(
      (id) =>
        html`<label class="check"
          ><input
            type="checkbox"
            name="agents"
            value="${id}"
            ${selected.includes(id) ? 'checked' : ''}
          />
          ${AGENT_LABELS[id]}</label
        >`,
    )}
  </fieldset>`;
}

/** The sign-up fields shared by the email form and the GitHub completion form. */
function signupFields(config: Config, values: FormValues): Html {
  const teamSize = fieldText(values, 'team_size');
  return html`<label
      >Company
      <input
        name="company"
        required
        maxlength="200"
        autocomplete="organization"
        value="${fieldText(values, 'company')}"
    /></label>
    <label
      >Team size
      <select name="team_size" required>
        <option value="">Choose a size</option>
        ${TEAM_SIZES.map(
          (s) => html`<option value="${s}" ${s === teamSize ? 'selected' : ''}>${s}</option>`,
        )}
      </select></label
    >
    ${agentChoices(fieldList(values, 'agents'))}
    <label
      >Role
      <input
        name="role"
        required
        maxlength="100"
        autocomplete="organization-title"
        value="${fieldText(values, 'role')}"
    /></label>
    ${countrySelect(fieldText(values, 'country'))}
    <label
      >How did you hear about Zentri?
      <input name="heard_from" required maxlength="200" value="${fieldText(values, 'heard_from')}"
    /></label>
    <label class="check"
      ><input type="checkbox" name="terms" required />
      <span>I accept the <a href="${config.terms.url}">terms of service</a>.</span></label
    >
    <label class="check"
      ><input type="checkbox" name="privacy" required />
      <span>I have read the <a href="${config.privacy.url}">privacy notice</a>.</span></label
    >
    <label class="check"
      ><input
        type="checkbox"
        name="marketing"
        ${fieldText(values, 'marketing') === 'on' ? 'checked' : ''}
      />
      <span>Send me occasional product news. Optional.</span></label
    >`;
}

export function signupPage(
  ctx: PageContext,
  config: Config,
  options: { values: FormValues; invalid: readonly string[]; github: boolean },
): Html {
  const { values } = options;
  return layout(
    ctx,
    'Sign up',
    html`<h1>Join the Zentri early access</h1>
      ${invalidNotice(options.invalid)}
      ${
        options.github
          ? html`<p><a href="/auth/github">Sign up with GitHub</a></p>
              <p>Or sign up with your work email.</p>`
          : ''
      }
      <form method="post" action="/signup">
        <label
          >Name
          <input
            name="name"
            required
            maxlength="100"
            autocomplete="name"
            value="${fieldText(values, 'name')}"
        /></label>
        <label
          >Work email
          <input
            type="email"
            name="email"
            required
            maxlength="254"
            autocomplete="email"
            value="${fieldText(values, 'email')}"
        /></label>
        ${signupFields(config, values)} ${turnstileWidget(config, 'signup')}
        <button type="submit">Sign up</button>
      </form>
      <p>Already signed up? <a href="/login">Sign in</a>.</p>`,
    { turnstile: true },
  );
}

export function loginPage(
  ctx: PageContext,
  config: Config,
  options: { invalid: readonly string[]; github: boolean },
): Html {
  return layout(
    ctx,
    'Sign in',
    html`<h1>Sign in</h1>
      ${invalidNotice(options.invalid)}
      ${options.github ? html`<p><a href="/auth/github">Sign in with GitHub</a></p>` : ''}
      <form method="post" action="/login">
        <label
          >Work email
          <input type="email" name="email" required maxlength="254" autocomplete="email"
        /></label>
        ${turnstileWidget(config, 'login')}
        <button type="submit">Email me a sign-in link</button>
      </form>
      <p>New here? <a href="/signup">Sign up</a>.</p>`,
    { turnstile: true },
  );
}

/** The one answer to every sign-up and sign-in, so it never tells whether an account exists. */
export function checkEmailPage(ctx: PageContext): Html {
  return layout(
    ctx,
    'Check your email',
    html`<h1>Check your email</h1>
      <p>If that address can use Zentri, a link is on its way. It works once, for 15 minutes.</p>`,
  );
}

export function verifyPage(ctx: PageContext, token: string): Html {
  return layout(
    ctx,
    'Confirm',
    html`<h1>Continue to Zentri</h1>
      <form method="post" action="/auth/verify">
        <input type="hidden" name="token" value="${token}" />
        <button type="submit">Continue</button>
      </form>`,
  );
}

export function invalidLinkPage(ctx: PageContext): Html {
  return layout(
    ctx,
    'Link expired',
    html`<h1>This link no longer works</h1>
      <p>Links work once, for 15 minutes. <a href="/login">Ask for a new one</a>.</p>`,
  );
}

export function completePage(
  ctx: PageContext,
  config: Config,
  options: { email: string; values: FormValues; invalid: readonly string[] },
): Html {
  return layout(
    ctx,
    'Finish signing up',
    html`<h1>Finish signing up</h1>
      <p>GitHub confirmed <strong>${options.email}</strong>.</p>
      ${invalidNotice(options.invalid)}
      <form method="post" action="/signup/complete">
        <label
          >Name
          <input
            name="name"
            required
            maxlength="100"
            autocomplete="name"
            value="${fieldText(options.values, 'name')}"
        /></label>
        ${signupFields(config, options.values)}
        <button type="submit">Sign up</button>
      </form>`,
  );
}
