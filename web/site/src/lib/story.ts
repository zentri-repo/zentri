// SPDX-License-Identifier: Apache-2.0

// The home page's collage: one feature, ENG-101, from the first request to
// the merge, as the people on it see it. The names are made up. What zt, the
// agent hooks and the Slack bot print is the product's own wording, with
// lines left out but none rewritten. A unit test holds every such line to
// the CLI, coordinator and Slack bot sources.
//
// Text in braces is a value the product fills in: a name, an ID, a project,
// a summary. The page shows it without the braces. Text between asterisks is
// bold, as the Slack bot marks it.

export interface TermLine {
  kind: 'command' | 'output' | 'warning';
  text: string;
  // What the person types at a prompt.
  typed?: string;
}

export interface TermPane {
  title: string;
  lines: TermLine[];
}

export interface Button {
  label: string;
  tone?: 'primary' | 'danger';
}

export interface Post {
  // Zentri's app, or a person's first name.
  by: string;
  lines: string[];
  buttons?: Button[];
}

export type Window = { kind: 'terminal'; panes: TermPane[] } | { kind: 'chat'; posts: Post[] };

export interface Step {
  at: string;
  who: string;
  role: string;
  caption: string;
  window: Window;
}

export const zentri = 'Zentri';

const queuedIntent = '0192f3a1-7c2e-7b4d-9a10-4e5ff4414369';
const request = '/zentri request {reports} {ENG-101: add CSV export to the reports page}';

export const steps: Step[] = [
  {
    at: '09:05',
    who: 'Pam',
    role: 'Product manager',
    caption: 'Pam asks for a CSV export of the reports page. She never opens a terminal.',
    window: {
      kind: 'chat',
      posts: [
        { by: 'Pam', lines: [request] },
        {
          by: zentri,
          lines: ['Your request is queued in *{reports}*. A developer picks it up from there.'],
        },
      ],
    },
  },
  {
    at: '09:30',
    who: 'Ana',
    role: 'Tech lead',
    caption: "Ana picks up Pam's request. Her agent starts on a branch of its own.",
    window: {
      kind: 'terminal',
      panes: [
        {
          title: "ana's terminal",
          lines: [
            { kind: 'command', text: `zt start --queued {${queuedIntent}}` },
            { kind: 'output', text: 'Started session {8d918b06} for intent {f4414369} ({new}).' },
            { kind: 'output', text: '  branch    {zentri/eng-101-8d918b06}' },
            { kind: 'output', text: 'Attach with: zt attach {8d918b06}' },
          ],
        },
      ],
    },
  },
  {
    at: '10:10',
    who: 'Dana',
    role: 'Designer',
    caption:
      'Dana asks for the same export. She sees it is already under way and follows it instead of asking twice.',
    window: {
      kind: 'chat',
      posts: [
        { by: 'Dana', lines: [request] },
        {
          by: zentri,
          lines: [
            '*Your request in {reports} duplicates work in progress.*',
            '{eng 101 add csv export reports page} ({active}, {pam})',
          ],
          buttons: [{ label: 'Watch it', tone: 'primary' }, { label: 'Ask the leads' }],
        },
        {
          by: zentri,
          lines: ['You are watching the matching work in *{reports}*. Its owner was told.'],
        },
      ],
    },
  },
  {
    at: '10:40',
    who: 'Ben',
    role: 'Engineer',
    caption:
      'Ben starts the same ticket. He hears before his agent starts, and watches the work instead of building it twice.',
    window: {
      kind: 'terminal',
      panes: [
        {
          title: "ben's terminal",
          lines: [
            { kind: 'command', text: 'zt start {"ENG-101: add CSV export to the reports page"}' },
            { kind: 'warning', text: 'This task matches existing work ({active_duplicate}).' },
            {
              kind: 'output',
              text: '  intent {f4414369}  {active}  {@pam}  score {1.00}  ticket {ENG-101}  session {8d918b06}',
            },
            { kind: 'output', text: '    {eng 101 add csv export reports page}' },
            { kind: 'output', text: 'Choices:' },
            {
              kind: 'output',
              text: "  {1}) join_as_watcher  watch the owner's work; the owner is told (default)",
            },
            { kind: 'output', text: '  {2}) escalate         ask the project leads to decide' },
            { kind: 'output', text: 'Choose 1-{2} or a name [join_as_watcher]: ', typed: '1' },
            {
              kind: 'output',
              text: "You now watch {@pam}'s work on intent {f4414369}. {@pam} was notified.",
            },
          ],
        },
      ],
    },
  },
  {
    at: '11:50',
    who: 'Pam',
    role: 'Product manager',
    caption:
      "Ana's agent has a product question. It goes to Pam, who asked for the work, and she answers in Slack.",
    window: {
      kind: 'chat',
      posts: [
        {
          by: zentri,
          lines: [
            '*An agent has a question for you* (from {ana})',
            '{Should the CSV export include archived reports?}',
          ],
          buttons: [{ label: 'Answer', tone: 'primary' }],
        },
        {
          by: zentri,
          lines: ['*Question answered*', 'Your answer: {Only active reports}'],
        },
      ],
    },
  },
  {
    at: '13:15',
    who: 'Ben',
    role: 'Engineer',
    caption:
      "Ben's agent, now on a date filter, goes to change a file Ana's agent is editing. The edit is stopped, and both agents are told.",
    window: {
      kind: 'terminal',
      panes: [
        {
          title: "ben's agent, on ENG-102",
          lines: [
            {
              kind: 'warning',
              text: 'Zentri: another session holds a file this edit would change.',
            },
            {
              kind: 'output',
              text: '- {src/report.go} is held by @{ana} (session {8d918b06}, working on "{eng 101 add csv export reports page}")',
            },
            {
              kind: 'output',
              text: 'Work on something else, or ask the holder to release it, then retry. Do not write the file another way.',
            },
          ],
        },
        {
          title: "ana's agent, on its next step",
          lines: [
            { kind: 'output', text: 'Zentri notices:' },
            {
              kind: 'output',
              text: "{- @ben's} session asked for {src/report.go}, which you hold. Release it when you are done.",
            },
          ],
        },
      ],
    },
  },
  {
    at: '14:30',
    who: 'Lena',
    role: 'Engineering director',
    caption:
      "Ana's agent wants a new table to log exports. A schema change waits for a lead, so Lena approves it from Slack.",
    window: {
      kind: 'chat',
      posts: [
        {
          by: zentri,
          lines: [
            '*A decision needs your review* (proposed by {ana})',
            '{Add an export log table (a schema migration)}',
          ],
          buttons: [
            { label: 'Approve', tone: 'primary' },
            { label: 'Reject', tone: 'danger' },
          ],
        },
        { by: zentri, lines: ['*Decision approved*'] },
      ],
    },
  },
];

// The page shows a value without the braces that mark it.
export function plain(text: string): string {
  return text.replace(/[{}]/g, '');
}

// A line split into plain and bold runs, the way Slack shows *bold*.
export function runs(text: string): { text: string; bold: boolean }[] {
  return plain(text)
    .split(/(\*[^*]+\*)/)
    .filter((part) => part !== '')
    .map((part) =>
      part.startsWith('*') && part.endsWith('*') && part.length > 1
        ? { text: part.slice(1, -1), bold: true }
        : { text: part, bold: false },
    );
}
