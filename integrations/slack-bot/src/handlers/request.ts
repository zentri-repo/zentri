// SPDX-License-Identifier: Apache-2.0
import type { IntentCheck, Registration, Resolution } from '../coordinator.js';
import type { PendingRequest } from '../pending.js';
import { choicesMessage, noticeMessage, refusalMessage, registeredMessage } from '../render.js';
import type { Message } from '../slack.js';
import {
  type Ack,
  type CommandAck,
  type Deps,
  type Interaction,
  logOutcome,
  outcomeOf,
  reply,
} from './deps.js';

export interface RequestInput extends Interaction {
  readonly responseUrl: string;
  readonly projectName: string | undefined;
  readonly prompt: string | undefined;
}

export interface ResolveInput extends Interaction {
  readonly responseUrl: string;
  readonly key: string;
  readonly resolution: Resolution;
}

const ACTION = 'request';

export async function handleRequest(
  deps: Deps,
  input: RequestInput,
  ack: CommandAck,
): Promise<void> {
  const { projectName, prompt } = input;
  if (projectName === undefined || prompt === undefined || prompt === '') {
    await ack(noticeMessage('Send /zentri request <project> <what you need>.'));
    return;
  }
  await ack(noticeMessage(`Checking ${projectName} for matching work…`));
  const { message, outcome } = await requestWork(deps, { ...input, projectName, prompt });
  await reply(deps, {
    responseUrl: input.responseUrl,
    reply: { kind: 'ephemeral', message },
    requestId: input.requestId,
    action: ACTION,
  });
  logOutcome(deps, { requestId: input.requestId, action: ACTION, outcome });
}

async function requestWork(
  deps: Deps,
  { user, projectName, prompt }: Interaction & { projectName: string; prompt: string },
): Promise<{ message: Message; outcome: string }> {
  const projects = await deps.coordinator.projects(user);
  if (!projects.ok) {
    return { message: refusalMessage(projects.error), outcome: outcomeOf(projects.error) };
  }
  const project = projects.value.find((candidate) => candidate.name === projectName);
  if (project === undefined) {
    return {
      message: noticeMessage(`You have no project named ${projectName} in Zentri.`),
      outcome: 'unknown_project',
    };
  }
  const checked = await deps.coordinator.checkIntent(user, { projectId: project.id, prompt });
  if (!checked.ok) {
    return { message: refusalMessage(checked.error), outcome: outcomeOf(checked.error) };
  }
  const request: PendingRequest = {
    user,
    projectId: project.id,
    projectName: project.name,
    prompt,
  };
  if (checked.value.classification !== 'new') {
    return { message: askForChoice(deps, request, checked.value), outcome: 'choices_shown' };
  }
  const registered = await deps.coordinator.registerIntent(user, {
    projectId: project.id,
    prompt,
    resolution: undefined,
  });
  return registered.ok
    ? settle(deps, request, registered.value)
    : { message: refusalMessage(registered.error), outcome: outcomeOf(registered.error) };
}

export async function handleResolve(deps: Deps, input: ResolveInput, ack: Ack): Promise<void> {
  await ack();
  const action = `resolve:${input.resolution}`;
  const taken = deps.pending.take({ key: input.key, user: input.user });
  if (!taken.ok) {
    await reply(deps, {
      responseUrl: input.responseUrl,
      reply: {
        kind: 'ephemeral',
        message: noticeMessage(
          taken.reason === 'wrong_user'
            ? 'Only the person who sent this request can choose here.'
            : 'This request expired. Send /zentri request again.',
        ),
      },
      requestId: input.requestId,
      action,
    });
    logOutcome(deps, { requestId: input.requestId, action, outcome: taken.reason });
    return;
  }
  const request = taken.value;
  const registered = await deps.coordinator.registerIntent(input.user, {
    projectId: request.projectId,
    prompt: request.prompt,
    resolution: input.resolution,
  });
  if (!registered.ok) {
    taken.restore();
    await reply(deps, {
      responseUrl: input.responseUrl,
      reply: { kind: 'ephemeral', message: refusalMessage(registered.error) },
      requestId: input.requestId,
      action,
    });
    logOutcome(deps, { requestId: input.requestId, action, outcome: outcomeOf(registered.error) });
    return;
  }
  const { message, outcome } = settle(deps, request, registered.value);
  await reply(deps, {
    responseUrl: input.responseUrl,
    reply: { kind: 'replace', message },
    requestId: input.requestId,
    action,
  });
  logOutcome(deps, { requestId: input.requestId, action, outcome });
}

function settle(
  deps: Deps,
  request: PendingRequest,
  registration: Registration,
): { message: Message; outcome: string } {
  if (registration.registered) {
    return {
      message: registeredMessage({
        projectName: request.projectName,
        intentId: registration.intent.id,
        status: registration.intent.status,
        summary: registration.intent.summary,
      }),
      outcome: `registered:${registration.intent.status}`,
    };
  }
  return {
    message: askForChoice(
      deps,
      request,
      registration.check,
      'The matching work changed. Choose again.',
    ),
    outcome: `not_registered:${registration.reason ?? 'unknown'}`,
  };
}

function askForChoice(
  deps: Deps,
  request: PendingRequest,
  check: IntentCheck,
  note?: string,
): Message {
  return choicesMessage({
    projectName: request.projectName,
    prompt: request.prompt,
    check,
    pendingKey: deps.pending.put(request),
    ...(note === undefined ? {} : { note }),
  });
}
