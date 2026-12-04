// Unpacked by the nontica daemon into ~/.nontica/extensions/ and loaded by
// pi. The run's configuration (server URL, human token, workspace / project /
// conversation / issue / agent ids) arrives through NONTICA_* environment
// variables instead of being baked into this file; nothing here is
// user-authored. Registers nontica_run_issue, nontica_api and — for a run
// with a project — nontica_create_issue, which call the nontica server's
// human API exactly as the user would from the desktop app.
export default function (pi) {
const server = (process.env.NONTICA_SERVER_URL || '').replace(/\/+$/, '');
const token = process.env.NONTICA_TOKEN || '';
const workspaceId = process.env.NONTICA_WORKSPACE_ID || '';
const projectId = process.env.NONTICA_PROJECT_ID || '';
// Reserved for future use (the old per-run template rendered it too); kept
// so the daemon always passes the full run context.
const projectRoot = process.env.NONTICA_PROJECT_ROOT || '';
const conversationId = process.env.NONTICA_CONVERSATION_ID || '';
const currentIssueId = process.env.NONTICA_ISSUE_ID || '';
const currentTaskId = process.env.NONTICA_TASK_ID || '';
const agentId = process.env.NONTICA_AGENT_ID || '';
// Fail fast at load time (the old template registered the tools and failed
// per call instead): a run without server / token / workspace never happens
// in the normal flow, and silently misconfigured runs must not surface as
// per-tool errors the model retries.
if (!server || !token || !workspaceId) {
	throw new Error('nontica-issue-tools: NONTICA_SERVER_URL / NONTICA_TOKEN / NONTICA_WORKSPACE_ID are required');
}

// Every call is bounded: a hung server must not leave the model stuck in a
// tool call (pi has no per-tool timeout).
const requestTimeoutMs = 15000;

async function callServer(path, init) {
	const res = await fetch(server + path, {
		...init,
		signal: AbortSignal.timeout(requestTimeoutMs),
		headers: {
			Authorization: 'Bearer ' + token,
			'Content-Type': 'application/json',
			...(init && init.headers ? init.headers : {}),
		},
	});
	if (!res.ok) {
		const text = await res.text();
		throw new Error('nontica server returned ' + res.status + ': ' + text);
	}
	if (res.status === 204) {
		return null;
	}
	return res.json();
}

async function createIssue(input) {
	// project_id is mandatory since workspaces/projects exist; the run's
	// project is the only legal value, so the tool pins it server-side.
	// default_agent_id inherits the agent of the conversation / run that
	// filed the issue, so later runs on it land on the same agent instead of
	// falling back to the project / workspace default. The source trailer
	// names where the issue was born: the conversation for a chat turn, this
	// run's task for an issue run (runIssue strips whichever trailer it
	// finds before reusing the description as a prompt).
	const sourceLine = conversationId !== ''
		? '\n\n来源：对话 ' + conversationId
		: '\n\n来源：run ' + currentTaskId;
	const body = {
		project_id: projectId,
		default_agent_id: agentId,
		title: String(input.title || '').trim(),
		description: String(input.description || '') + sourceLine,
	};
	const issue = await callServer('/api/workspaces/' + workspaceId + '/issues', {
		method: 'POST',
		body: JSON.stringify(body),
	});
	return 'Created issue ' + issue.id + ' (project ' + projectId + '). See it in the Issues page.';
}

async function runIssue(input) {
	input = input || {};
	const issueId = String(input.issue_id || '').trim();
	if (issueId === '') {
		throw new Error('issue_id is required');
	}
	// Self-reference guard: this run already belongs to that issue — progress
	// goes into the final report (the server stores it as the run's comment),
	// not a nested dispatch. Marked as a tool error so the model treats the
	// message as a refusal instead of a result to relay.
	if (issueId === currentIssueId) {
		const refusal = 'this run belongs to that issue; reply in your final message instead';
		return { __error: refusal, isError: true };
	}
	const issue = await callServer('/api/workspaces/' + workspaceId + '/issues/' + issueId, { method: 'GET' });
	// Default prompt = the issue itself; the model may pass a focused prompt
	// instead (e.g. "only reproduce the bug"). The source trailer create_issue
	// appended is dropped (either form) so the spawned run does not inherit
	// chat / run meta.
	const rawDescription = String(issue.description || '');
	const cut = rawDescription.indexOf('\n\n来源：');
	const description = (cut === -1 ? rawDescription : rawDescription.slice(0, cut)).trim();
	const prompt = String(input.prompt || '').trim() || 'Run issue ' + issueId + ': ' + issue.title + '\n\n' + description;
	// Comments are the dispatch channel (12-03-issue-as-thread): the server
	// folds the comment into the issue's queued / running run or dispatches a
	// new one and tells us which.
	const res = await callServer('/api/workspaces/' + workspaceId + '/issues/' + issueId + '/comments', {
		method: 'POST',
		body: JSON.stringify({ body: prompt, agent_id: agentId }),
	});
	const dispatch = String((res && res.dispatch) || 'none');
	return dispatch === 'none'
		? 'Comment left on issue ' + issueId
		: 'Run ' + dispatch + ' on issue ' + issueId;
}

async function createProject(input) {
	// The server validates root_path (absolute, cleaned) and never stats it:
	// the directory may be created later by the user. A 409 means a project
	// with that root_path already exists in this workspace; the server's own
	// message is surfaced verbatim so the model can relay it.
	const name = String(input.name || '').trim();
	const rootPath = String(input.root_path || '').trim();
	if (name === '') {
		throw new Error('name is required');
	}
	if (rootPath === '') {
		throw new Error('root_path is required (absolute path of the project directory)');
	}
	const body = {
		name: name,
		root_path: rootPath,
		instruction: String(input.instruction || ''),
		default_agent_id: agentId,
	};
	const project = await callServer('/api/workspaces/' + workspaceId + '/projects', {
		method: 'POST',
		body: JSON.stringify(body),
	});
	return 'Created project ' + project.id + ' ("' + project.name + '", root ' + project.root_path + ') in this workspace. See it in the Projects page; a new conversation under it starts on that directory.';
}

async function listProjects() {
	// Read-only. The id is what update_project / delete_project take, so this
	// is the first step of every project change the agent is asked for.
	const res = await callServer('/api/workspaces/' + workspaceId + '/projects', { method: 'GET' });
	const projects = Array.isArray(res && res.projects) ? res.projects : [];
	if (projects.length === 0) {
		return 'No projects in this workspace yet.';
	}
	return projects
		.map(function (p) {
			return p.id + ' — ' + String(p.name || '') + ' — ' + String(p.root_path || '') + (p.id === projectId ? ' (current)' : '');
		})
		.join('\n');
}

async function updateProject(input) {
	// Only the fields the model actually sent go into the body: the server's
	// PATCH is all-pointer, so an absent key keeps the stored value. An empty
	// instruction ('') is a real value here — it clears the instruction; null
	// means "not sent" for every field and is skipped.
	const id = String((input && input.project_id) || '').trim();
	if (id === '') {
		throw new Error('project_id is required');
	}
	const body = {};
	if (input.name !== undefined && input.name !== null) {
		body.name = String(input.name).trim();
		if (body.name === '') {
			throw new Error('name must not be empty');
		}
	}
	if (input.root_path !== undefined && input.root_path !== null) {
		body.root_path = String(input.root_path).trim();
		if (body.root_path === '') {
			throw new Error('root_path must not be empty');
		}
	}
	if (input.instruction !== undefined && input.instruction !== null) {
		body.instruction = String(input.instruction);
	}
	if (Object.keys(body).length === 0) {
		throw new Error('nothing to update: pass name, root_path or instruction');
	}
	const project = await callServer('/api/workspaces/' + workspaceId + '/projects/' + id, {
		method: 'PATCH',
		body: JSON.stringify(body),
	});
	// The instruction line describes what THIS call did, never the stored
	// row: a name-only change must not read as "instruction cleared".
	let text = 'Updated project ' + project.id + ' ("' + project.name + '", root ' + project.root_path + ')';
	if (body.instruction !== undefined) {
		text += body.instruction.trim() === '' ? '; instruction cleared' : '; instruction updated';
	}
	return text + '.';
}

async function deleteProject(input) {
	// The server answers 204 with no body, which callServer turns into null, so
	// the success text is built from the request, not the response. A 409 means
	// the project still has queued / running tasks; the server's message is
	// surfaced verbatim.
	const id = String((input && input.project_id) || '').trim();
	if (id === '') {
		throw new Error('project_id is required');
	}
	await callServer('/api/workspaces/' + workspaceId + '/projects/' + id, { method: 'DELETE' });
	return 'Deleted project ' + id + '.';
}

pi.registerTool({
	name: 'nontica_run_issue',
	label: 'Run issue',
	description: 'Progress an existing issue (any issue of this workspace) by leaving a comment on it: the server folds the comment into the issue\'s queued or running run, or dispatches a new run when none is active. Use it when the user asks to run, start or kick off an issue mentioned in the chat, or to nudge an already-running one with new instructions. Calling it on the issue THIS run belongs to is refused — reply in your final message instead.',
	parameters: {
		type: 'object',
		properties: {
			issue_id: { type: 'string', description: 'Issue id (UUID).' },
			prompt: { type: 'string', description: 'Optional prompt for the run; defaults to the issue title and description.' },
		},
		required: ['issue_id'],
	},
	async execute(toolCallId, input) {
		try {
			const text = await runIssue(input);
			if (text && typeof text === 'object') {
				return { content: [{ type: 'text', text: text.__error }], details: {}, isError: true };
			}
			return { content: [{ type: 'text', text }], details: {}, isError: false };
		} catch (err) {
			return { content: [{ type: 'text', text: String(err && err.message ? err.message : err) }], details: {}, isError: true };
		}
	},
});

// Per-action validation for nontica_api: the schema pins action only, so a
// missing or wrongly typed field is caught here and comes back as an isError
// result naming the expected fields — never as a throw or a half-built
// request. The four functions below keep their own guards for the cases this
// check deliberately lets through (e.g. an explicitly empty update value).
function nonticaApiValidationError(action, input) {
	const hasText = function (key) {
		return typeof input[key] === 'string' && input[key].trim() !== '';
	};
	const isStringOrNull = function (key) {
		const value = input[key];
		return value === undefined || value === null || typeof value === 'string';
	};
	switch (action) {
	case 'create_project':
		if (!hasText('name') || !hasText('root_path')) {
			return 'create_project requires: name (string), root_path (string)';
		}
		if (!isStringOrNull('instruction')) {
			return 'create_project: instruction must be a string';
		}
		return '';
	case 'list_projects':
		return '';
	case 'update_project':
		if (!hasText('project_id')) {
			return 'update_project requires: project_id (string)';
		}
		if (!isStringOrNull('name') || !isStringOrNull('root_path') || !isStringOrNull('instruction')) {
			return 'update_project: name, root_path and instruction must be strings';
		}
		return '';
	case 'delete_project':
		if (!hasText('project_id')) {
			return 'delete_project requires: project_id (string)';
		}
		return '';
	default:
		return 'unknown action "' + action + '": expected create_project, list_projects, update_project or delete_project';
	}
}

pi.registerTool({
	name: 'nontica_api',
	label: 'Nontica API',
	description:
		'Run one nontica workspace management operation; action picks which. create_project (register a project — needs name (string) and root_path (string), optional instruction (string); the directory may not exist yet, and this conversation does NOT switch to the new project), list_projects (read-only — list every project in this workspace as "id — name — root_path", the current one marked; call it first to find ids), update_project (change a project — needs project_id (string), optional name / root_path / instruction (string); only the fields passed change, an empty instruction clears it), delete_project (permanently delete a project with EVERY task, issue, conversation and transcript under it — needs project_id (string); cannot be undone, confirm with the user first).',
	parameters: {
		type: 'object',
		properties: {
			action: { type: 'string', enum: ['create_project', 'list_projects', 'update_project', 'delete_project'], description: 'The management operation to run.' },
			name: { type: 'string', description: 'create_project / update_project: project name.' },
			root_path: { type: 'string', description: 'create_project / update_project: absolute path of the project directory on this machine.' },
			instruction: { type: 'string', description: 'create_project / update_project: project instruction appended after the agent instruction on every task; an empty string clears it on update.' },
			project_id: { type: 'string', description: 'update_project / delete_project: project id (UUID) from a list_projects call.' },
		},
		required: ['action'],
	},
	async execute(toolCallId, input) {
		input = input || {};
		const action = String(input.action || '').trim();
		const invalid = nonticaApiValidationError(action, input);
		if (invalid !== '') {
			return { content: [{ type: 'text', text: invalid }], details: {}, isError: true };
		}
		try {
			switch (action) {
			case 'create_project':
				return { content: [{ type: 'text', text: await createProject(input) }], details: {}, isError: false };
			case 'list_projects':
				return { content: [{ type: 'text', text: await listProjects(input) }], details: {}, isError: false };
			case 'update_project':
				return { content: [{ type: 'text', text: await updateProject(input) }], details: {}, isError: false };
			case 'delete_project':
				return { content: [{ type: 'text', text: await deleteProject(input) }], details: {}, isError: false };
			}
			return { content: [{ type: 'text', text: 'unknown action "' + action + '"' }], details: {}, isError: true };
		} catch (err) {
			return { content: [{ type: 'text', text: String(err && err.message ? err.message : err) }], details: {}, isError: true };
		}
	},
});

// create_issue is only registered for a run that belongs to a project: an
// issue must carry a project_id, and a project-less conversation (since
// 11-30) has none to pin. The helper createIssue stays defined either way
// (it is unused without the tool, which costs nothing).
if (projectId !== '') {
	pi.registerTool({
		name: 'nontica_create_issue',
		label: 'Create issue',
		description: 'File a new issue in the current project (same workspace, same project). Use it when the user asks to track, file or remember something as an issue, or when you discover work that should be scheduled separately. The new issue inherits the current agent as its default agent, so later runs on it start on the same agent.',
		parameters: {
			type: 'object',
			properties: {
				title: { type: 'string', description: 'Issue title; keep it short and actionable.' },
				description: { type: 'string', description: 'Markdown description. The tool appends a source line naming where this issue was born (the conversation, or this run\'s task).' },
			},
			required: ['title'],
		},
		async execute(toolCallId, input) {
			try {
				return { content: [{ type: 'text', text: await createIssue(input) }], details: {} };
			} catch (err) {
				return { content: [{ type: 'text', text: String(err && err.message ? err.message : err) }], details: {}, isError: true };
			}
		},
	});
}
}
