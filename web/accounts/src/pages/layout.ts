// SPDX-License-Identifier: Apache-2.0
import { html, raw } from 'hono/html';
import type { HtmlEscapedString } from 'hono/utils/html';

export type Html = HtmlEscapedString | Promise<HtmlEscapedString>;

export interface PageContext {
  readonly nonce: string;
  readonly signedIn: { readonly csrf: string; readonly admin: boolean } | null;
}

const CSS = `
:root { color-scheme: light dark; font-family: system-ui, sans-serif; line-height: 1.5; }
body { margin: 0 auto; max-width: 44rem; padding: 1rem; }
header { display: flex; gap: 1rem; align-items: center; border-bottom: 1px solid #8884; padding-bottom: .5rem; }
header .brand { font-weight: 700; margin-right: auto; text-decoration: none; color: inherit; }
header form { margin: 0; }
label { display: block; margin: .75rem 0; }
label.check { display: flex; gap: .5rem; align-items: baseline; margin: .25rem 0; }
input:not([type=checkbox]), select { display: block; width: 100%; box-sizing: border-box; padding: .4rem; font: inherit; }
fieldset { border: 1px solid #8886; margin: .75rem 0; }
button { font: inherit; padding: .4rem .9rem; cursor: pointer; }
button.link { background: none; border: none; padding: 0; text-decoration: underline; color: inherit; }
.error { border-left: 4px solid #c33; padding: .25rem .75rem; background: #c331; }
.note { color: #666a; font-size: .9rem; }
table { border-collapse: collapse; width: 100%; font-size: .9rem; }
th, td { border-bottom: 1px solid #8884; padding: .3rem; text-align: left; vertical-align: top; }
pre, code { font-family: ui-monospace, monospace; }
pre { padding: .5rem; background: #8882; overflow-x: auto; }
section { margin: 1.5rem 0; }
.inline { display: inline; }
`;

export function csrfField(csrf: string): Html {
  return html`<input type="hidden" name="_csrf" value="${csrf}" />`;
}

export function layout(
  ctx: PageContext,
  title: string,
  body: Html,
  options: { turnstile?: boolean } = {},
): Html {
  const nav =
    ctx.signedIn === null
      ? html`<a href="/signup">Sign up</a> <a href="/login">Sign in</a>`
      : html`<a href="/dashboard">Dashboard</a>
          ${ctx.signedIn.admin ? html`<a href="/admin">Admin</a>` : ''}
          <form method="post" action="/logout" class="inline">
            ${csrfField(ctx.signedIn.csrf)}<button class="link">Sign out</button>
          </form>`;
  const turnstile =
    options.turnstile === true
      ? html`<script
          src="https://challenges.cloudflare.com/turnstile/v0/api.js"
          async
          defer
          nonce="${ctx.nonce}"
        ></script>`
      : '';
  return html`<!doctype html>
    <html lang="en">
      <head>
        <meta charset="utf-8" />
        <meta name="viewport" content="width=device-width, initial-scale=1" />
        <title>${title} · Zentri</title>
        <style nonce="${ctx.nonce}">
          ${raw(CSS)}
        </style>
        ${turnstile}
      </head>
      <body>
        <header><a class="brand" href="/">Zentri</a>${nav}</header>
        <main>${body}</main>
      </body>
    </html>`;
}

export type ErrorStatus = 400 | 403 | 404 | 413 | 429 | 500 | 503;

const ERRORS: Readonly<Record<ErrorStatus, { title: string; text: string }>> = {
  400: { title: 'Bad request', text: 'That request could not be used. Go back and try again.' },
  403: { title: 'Refused', text: 'That request was refused. Reload the page and try again.' },
  404: { title: 'Not found', text: 'There is nothing here.' },
  413: { title: 'Too large', text: 'That request was too large.' },
  429: { title: 'Too many requests', text: 'Too many requests. Wait a while and try again.' },
  500: { title: 'Error', text: 'Something went wrong on our side. Try again later.' },
  503: { title: 'Unavailable', text: 'This is unavailable right now. Try again later.' },
};

export function errorPage(ctx: PageContext, status: ErrorStatus): Html {
  const { title, text } = ERRORS[status];
  return layout(
    ctx,
    title,
    html`<h1>${title}</h1>
      <p>${text}</p>`,
  );
}
