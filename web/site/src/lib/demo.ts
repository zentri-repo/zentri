// SPDX-License-Identifier: Apache-2.0

// The home page's terminal demo. Two engineers start the same ticket. Every
// line is copied from the README's quickstart, except ben's prompt, which is
// what `zt start` asks on a terminal (cli/internal/app/start.go). A unit test
// holds the lines to those sources.
export type LineKind = 'command' | 'output' | 'detail' | 'warning' | 'prompt';

export interface DemoLine {
  kind: LineKind;
  text: string;
  // Milliseconds to wait before this line appears.
  wait: number;
}

export interface DemoPane {
  who: string;
  lines: DemoLine[];
}

const task = 'zt start "ENG-101: add CSV export to the reports page"';

export const panes: DemoPane[] = [
  {
    who: 'ana',
    lines: [
      { kind: 'command', text: task, wait: 700 },
      {
        kind: 'warning',
        text: "INSECURE: local-dev runs the agent directly on this machine with your user's permissions. There is no sandbox and no egress policy, ...",
        wait: 1100,
      },
      { kind: 'output', text: 'Started session 8d918b06 for intent f4414369 (new).', wait: 500 },
      { kind: 'detail', text: '  branch    zentri/eng-101-8d918b06', wait: 120 },
      {
        kind: 'detail',
        text: '  worktree  ~/.local/share/zentri/worktrees/myapp/eng-101-8d918b06',
        wait: 120,
      },
      { kind: 'output', text: 'Attach with: zt attach 8d918b06', wait: 120 },
    ],
  },
  {
    who: 'ben',
    lines: [
      { kind: 'command', text: task, wait: 2200 },
      { kind: 'output', text: 'This task matches existing work (active_duplicate).', wait: 1100 },
      {
        kind: 'detail',
        text: '  intent f4414369  active  @ana  score 1.00  ticket ENG-101  session 8d918b06',
        wait: 150,
      },
      { kind: 'detail', text: '    eng 101 add csv export reports page', wait: 150 },
      { kind: 'output', text: 'Choices:', wait: 400 },
      {
        kind: 'output',
        text: "  1) join_as_watcher  watch the owner's work; the owner is told (default)",
        wait: 150,
      },
      { kind: 'output', text: '  2) escalate         ask the project leads to decide', wait: 150 },
      { kind: 'prompt', text: 'Choose 1-2 or a name [join_as_watcher]: ', wait: 400 },
      {
        kind: 'output',
        text: "You now watch @ana's work on intent f4414369. @ana was notified.",
        wait: 2000,
      },
    ],
  },
];

// The text a terminal would show for a line, with the shell prompt.
export function shown(line: DemoLine): string {
  return line.kind === 'command' ? `$ ${line.text}` : line.text;
}
