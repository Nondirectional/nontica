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
	if (dispatch === 'none') {
		return 'Comment left on issue ' + issueId;
	}
	// The response carries the full task when the server dispatched or touched a
	// run; without an id there is nothing honest to report, so the old shape is
	// kept instead of inventing one.
	const runId = (res && res.run && res.run.id) ? String(res.run.id) : '';
	if (runId === '') {
		return 'Run ' + dispatch + ' on issue ' + issueId;
	}
	switch (dispatch) {
	case 'queued':
		return 'Started run ' + runId + ' on issue ' + issueId + '. Poll it with nontica_api get_task.';
	case 'coalesced':
		return 'Comment folded into the queued run ' + runId + ' on issue ' + issueId + '.';
	case 'steered':
		return 'Comment folded into the running run ' + runId + ' on issue ' + issueId + '. Poll it with nontica_api get_task.';
	default:
		return 'Run ' + dispatch + ' on issue ' + issueId;
	}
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

// agentBodyFromInput builds the create / update body from the whitelist
// only. Runtime binding, skills and the MCP / extension trust switches
// stay operator-only: passing one is an error, never silently dropped,
// so the model learns this tool does not own them.
function agentBodyFromInput(action, input) {
	const forbidden = ['mcp', 'mcp_enabled', 'mcp_inherit_pi', 'extensions_inherit_pi', 'skills', 'runtime_id'];
	for (const key of forbidden) {
		if (input[key] !== undefined) {
			throw new Error(action + ': ' + key + ' is not settable through this tool');
		}
	}
	const body = {};
	if (input.name !== undefined && input.name !== null) body.name = String(input.name);
	if (input.model !== undefined && input.model !== null) body.model = String(input.model);
	if (input.thinking_level !== undefined && input.thinking_level !== null) body.thinking_level = String(input.thinking_level);
	if (input.instruction !== undefined && input.instruction !== null) body.instruction = String(input.instruction);
	if (input.max_concurrent_tasks !== undefined && input.max_concurrent_tasks !== null) body.max_concurrent_tasks = Number(input.max_concurrent_tasks);
	if (input.followup_suggestions !== undefined && input.followup_suggestions !== null) body.followup_suggestions = Boolean(input.followup_suggestions);
	// The server stores thinking_level without checking it against the enum the
	// rest of the product uses, so an unknown value would silently change how
	// the agent runs; the JS side is the gate.
	if (body.thinking_level !== undefined && body.thinking_level !== '' &&
			['off', 'minimal', 'low', 'medium', 'high', 'xhigh'].indexOf(body.thinking_level) === -1) {
		throw new Error('thinking_level must be one of off, minimal, low, medium, high, xhigh (or "" to clear)');
	}
	return body;
}

async function createAgent(input) {
	// The agent is created unbound: runtime_id is operator-only, so the server
	// may schedule its runs on any online runtime until the user binds one.
	const name = String(input.name || '').trim();
	if (name === '') {
		throw new Error('name is required');
	}
	const body = agentBodyFromInput('create_agent', input);
	const agent = await callServer('/api/workspaces/' + workspaceId + '/agents', {
		method: 'POST',
		body: JSON.stringify(body),
	});
	return 'Created agent ' + agent.id + ' — ' + agent.name + '. Adjust it with update_agent.';
}

async function listAgents() {
	// Read-only, and the source of every agent_id this tool accepts. model,
	// thinking_level and instruction are omitempty server-side: an unset one is
	// an absent key, so the '(default)' fallback is what keeps the line honest.
	const res = await callServer('/api/workspaces/' + workspaceId + '/agents', { method: 'GET' });
	const agents = Array.isArray(res && res.agents) ? res.agents : [];
	if (agents.length === 0) {
		return 'No agents in this workspace.';
	}
	return agents
		.map(function (a) {
			return a.id + ' — ' + String(a.name || '') +
				' — model=' + (a.model || '(default)') +
				' thinking=' + (a.thinking_level || '(default)') +
				' max=' + a.max_concurrent_tasks +
				(a.system_key ? ' (workspace agent)' : '') +
				(a.id === agentId ? ' (current)' : '');
		})
		.join('\n');
}

async function updateAgent(input) {
	// All-pointer PATCH: only the fields the model sent change. model,
	// thinking_level and instruction accept '' as a real value that clears the
	// stored one; null means "not sent".
	const id = String((input && input.agent_id) || '').trim();
	if (id === '') {
		throw new Error('agent_id is required');
	}
	const body = agentBodyFromInput('update_agent', input);
	if (Object.keys(body).length === 0) {
		throw new Error('nothing to update: pass name, model, thinking_level, instruction, max_concurrent_tasks or followup_suggestions');
	}
	await callServer('/api/workspaces/' + workspaceId + '/agents/' + id, {
		method: 'PATCH',
		body: JSON.stringify(body),
	});
	// The line describes THIS call only: a name change must not read as "model
	// cleared".
	let text = 'Updated agent ' + id;
	if (body.name !== undefined) text += '; name updated';
	if (body.model !== undefined) text += body.model === '' ? '; model cleared' : '; model updated';
	if (body.thinking_level !== undefined) text += body.thinking_level === '' ? '; thinking_level cleared' : '; thinking_level updated';
	if (body.instruction !== undefined) text += body.instruction === '' ? '; instruction cleared' : '; instruction updated';
	if (body.max_concurrent_tasks !== undefined) text += '; max_concurrent_tasks=' + body.max_concurrent_tasks;
	if (body.followup_suggestions !== undefined) text += '; followup_suggestions=' + body.followup_suggestions;
	return text + '.';
}

async function deleteAgent(input) {
	// 204 → null, so the text comes from the request. A 409 means the agent
	// still has active tasks or unarchived conversations; the server's message
	// is surfaced verbatim.
	const id = String((input && input.agent_id) || '').trim();
	if (id === '') {
		throw new Error('agent_id is required');
	}
	await callServer('/api/workspaces/' + workspaceId + '/agents/' + id, { method: 'DELETE' });
	return 'Deleted agent ' + id + '.';
}

async function listIssues(input) {
	// project_id defaults to the run's own project when the run has one; a
	// project-less conversation lists the whole workspace unless it names one.
	const requested = String((input && input.project_id) || '').trim();
	const status = String((input && input.status) || '').trim();
	const params = new URLSearchParams();
	if (requested !== '') {
		params.set('project_id', requested);
	} else if (projectId !== '') {
		params.set('project_id', projectId);
	}
	if (status !== '') params.set('status', status);
	// Validation has already refused anything but integers here.
	const limit = integerFromInput(input && input.limit);
	if (limit !== null) params.set('limit', String(limit));
	const offset = integerFromInput(input && input.offset);
	if (offset !== null) params.set('offset', String(offset));
	const res = await callServer('/api/workspaces/' + workspaceId + '/issues' + (params.toString() ? '?' + params.toString() : ''), { method: 'GET' });
	const issues = Array.isArray(res && res.issues) ? res.issues : [];
	if (issues.length === 0) {
		// The message names the scope the query actually had: a run inside a
		// project is scoped to it whether or not the model passed project_id.
		const scoped = params.has('project_id');
		if (scoped && status !== '') return 'No ' + status + ' issues in this project.';
		if (scoped) return 'No issues in this project.';
		if (status !== '') return 'No ' + status + ' issues in this workspace.';
		return 'No issues in this workspace.';
	}
	return issues
		.map(function (i) {
			// Without a project of its own the caller cannot tell which project an
			// issue belongs to, so the id is appended in that case only.
			return i.id + ' — [' + i.status + '] ' + String(i.title || '') +
				' — auto_run=' + (i.auto_run ? 'on' : 'off') +
				(i.project_id && projectId === '' ? ' — project ' + i.project_id : '');
		})
		.join('\n');
}

async function updateIssue(input) {
	// All-pointer PATCH. '' is a real value for description (clear) and
	// default_agent_id (unset). cwd is derived from the project server-side and
	// has no place here.
	const id = String((input && input.issue_id) || '').trim();
	if (id === '') {
		throw new Error('issue_id is required');
	}
	if (input.cwd !== undefined && input.cwd !== null) {
		throw new Error('update_issue: cwd is derived from the project and cannot be changed');
	}
	const body = {};
	if (input.title !== undefined && input.title !== null) body.title = String(input.title);
	if (input.description !== undefined && input.description !== null) body.description = String(input.description);
	if (input.status !== undefined && input.status !== null) body.status = String(input.status);
	if (input.default_agent_id !== undefined && input.default_agent_id !== null) body.default_agent_id = String(input.default_agent_id);
	if (input.auto_run !== undefined && input.auto_run !== null) body.auto_run = Boolean(input.auto_run);
	if (Object.keys(body).length === 0) {
		throw new Error('nothing to update: pass title, description, status, default_agent_id or auto_run');
	}
	await callServer('/api/workspaces/' + workspaceId + '/issues/' + id, {
		method: 'PATCH',
		body: JSON.stringify(body),
	});
	let text = 'Updated issue ' + id;
	if (body.title !== undefined) text += '; title updated';
	if (body.description !== undefined) text += body.description === '' ? '; description cleared' : '; description updated';
	if (body.status !== undefined) text += '; status=' + body.status;
	if (body.default_agent_id !== undefined) text += body.default_agent_id === '' ? '; default_agent_id unset' : '; default_agent_id=' + body.default_agent_id;
	if (body.auto_run !== undefined) text += '; auto_run=' + body.auto_run;
	return text + '.';
}

function renderTask(t) {
	const id = t.id;
	let head = 'task ' + id + ' — ' + t.status + ' — source=' + (t.source || '') + ' — agent=' + (t.agent_id || '');
	if (t.issue_id) head += ' — issue=' + t.issue_id;
	if (t.attempt > 1 || t.max_attempts > 1) head += ' — attempt ' + t.attempt + '/' + t.max_attempts;
	const terminal = t.status === 'completed' || t.status === 'failed' || t.status === 'cancelled';
	if (!terminal) {
		return head + '\nStill running; poll again later with get_task.';
	}
	const lines = [head];
	if (t.status === 'failed' && (t.failure_reason || t.error)) {
		lines.push('failed: ' + (t.failure_reason || 'unknown') + (t.error ? ' — ' + t.error : ''));
	}
	if (t.status === 'cancelled') {
		lines.push('cancelled' + (t.error ? ': ' + t.error : '') + '.');
	}
	const output = (t.result && typeof t.result.output === 'string') ? t.result.output : '';
	if (output !== '') {
		const limit = 4000;
		const shown = output.length > limit ? output.slice(0, limit) : output;
		lines.push('output:\n' + shown);
		if (output.length > limit) {
			lines.push('[output truncated: ' + output.length + ' chars total; the full report is in the task\'s run_result comment on the issue]');
		}
	} else if (t.status === 'completed') {
		lines.push('(no output)');
	}
	return lines.join('\n');
}

async function getTask(input) {
	// Read-only poll for a run nontica_run_issue started. Terminal runs carry
	// the final output (truncated here; the issue's run_result comment keeps the
	// full report).
	const id = String((input && input.task_id) || '').trim();
	if (id === '') {
		throw new Error('task_id is required');
	}
	const task = await callServer('/api/workspaces/' + workspaceId + '/tasks/' + id, { method: 'GET' });
	return renderTask(task);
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
// request. The functions below keep their own guards for the cases this check
// deliberately lets through (e.g. an explicitly empty update value).
// An integer field the model may send as a number or a numeric string. '',
// booleans, arrays and objects coerce to 0 / 1 through Number(), so any other
// type is refused rather than coerced.
function integerFromInput(value) {
	if (typeof value === 'number' || (typeof value === 'string' && value.trim() !== '')) {
		const n = Number(value);
		if (Number.isInteger(n)) return n;
	}
	return null;
}

function nonticaApiValidationError(action, input) {
	const hasText = function (key) {
		return typeof input[key] === 'string' && input[key].trim() !== '';
	};
	const isStringOrNull = function (key) {
		const value = input[key];
		return value === undefined || value === null || typeof value === 'string';
	};
	const isBooleanOrNull = function (key) {
		const value = input[key];
		return value === undefined || value === null || typeof value === 'boolean';
	};
	const isIntegerOrNull = function (key, min) {
		if (input[key] === undefined || input[key] === null) return true;
		const n = integerFromInput(input[key]);
		return n !== null && n >= min;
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
	case 'create_agent':
		if (!hasText('name')) return 'create_agent requires: name (string)';
		if (!isStringOrNull('model') || !isStringOrNull('thinking_level') || !isStringOrNull('instruction')) return 'create_agent: model, thinking_level and instruction must be strings';
		if (!isIntegerOrNull('max_concurrent_tasks', 1)) return 'create_agent: max_concurrent_tasks must be an integer >= 1';
		if (!isBooleanOrNull('followup_suggestions')) return 'create_agent: followup_suggestions must be a boolean';
		return '';
	case 'list_agents':
		return '';
	case 'update_agent':
		if (!hasText('agent_id')) return 'update_agent requires: agent_id (string)';
		if (!isStringOrNull('name') || !isStringOrNull('model') || !isStringOrNull('thinking_level') || !isStringOrNull('instruction')) return 'update_agent: name, model, thinking_level and instruction must be strings';
		if (!isIntegerOrNull('max_concurrent_tasks', 1)) return 'update_agent: max_concurrent_tasks must be an integer >= 1';
		if (!isBooleanOrNull('followup_suggestions')) return 'update_agent: followup_suggestions must be a boolean';
		return '';
	case 'delete_agent':
		if (!hasText('agent_id')) return 'delete_agent requires: agent_id (string)';
		return '';
	case 'get_task':
		if (!hasText('task_id')) return 'get_task requires: task_id (string)';
		return '';
	case 'list_issues':
		if (!isStringOrNull('project_id') || !isStringOrNull('status')) return 'list_issues: project_id and status must be strings';
		if (!isIntegerOrNull('limit', 1)) return 'list_issues: limit must be a positive integer';
		if (!isIntegerOrNull('offset', 0)) return 'list_issues: offset must be a non-negative integer';
		return '';
	case 'update_issue':
		if (!hasText('issue_id')) return 'update_issue requires: issue_id (string)';
		if (!isStringOrNull('title') || !isStringOrNull('description') || !isStringOrNull('status') || !isStringOrNull('default_agent_id')) return 'update_issue: title, description, status and default_agent_id must be strings';
		if (input.auto_run !== undefined && input.auto_run !== null && typeof input.auto_run !== 'boolean') return 'update_issue: auto_run must be a boolean';
		return '';
	default:
		return 'unknown action "' + action + '": expected create_project, list_projects, update_project, delete_project, create_agent, list_agents, update_agent, delete_agent, list_issues, update_issue or get_task';
	}
}

pi.registerTool({
	name: 'nontica_api',
	label: 'Nontica API',
	description:
		'Run one nontica workspace management operation; action picks which. create_project (register a project — needs name (string) and root_path (string), optional instruction (string); the directory may not exist yet, and this conversation does NOT switch to the new project), list_projects (read-only — list every project in this workspace as "id — name — root_path", the current one marked; call it first to find ids), update_project (change a project — needs project_id (string), optional name / root_path / instruction (string); only the fields passed change, an empty instruction clears it), delete_project (permanently delete a project with EVERY task, issue, conversation and transcript under it — needs project_id (string); cannot be undone, confirm with the user first). create_agent (register a new agent in this workspace — needs name (string), optional model / thinking_level / instruction (string), max_concurrent_tasks (integer), followup_suggestions (boolean); the new agent is not bound to a runtime, so it may run on any online runtime; runtime binding, skills and MCP servers are NOT settable here), list_agents (read-only — list every agent as "id — name — model=… thinking=… max=…", the current one marked), update_agent (change an agent — needs agent_id (string), optional name / model / thinking_level / instruction / max_concurrent_tasks / followup_suggestions; only the fields passed change, an empty model / thinking_level / instruction clears it), delete_agent (permanently delete an agent — needs agent_id (string); the server refuses while it has active tasks or unarchived conversations; cannot be undone, confirm with the user first), list_issues (read-only — list issues, by default only those of the current project, optionally filtered by status (open / in_progress / in_review / done / cancelled); pass project_id to pick another project), update_issue (change an issue — needs issue_id (string), optional title / description / status / default_agent_id / auto_run (boolean); only the fields passed change; auto_run turns idle auto-run on or off for that issue; the server rejects status moves it does not allow), get_task (read-only — fetch one run by task_id, the id nontica_run_issue returns; terminal runs include their final output, long output is truncated).',
	parameters: {
		type: 'object',
		properties: {
			action: { type: 'string', enum: ['create_project', 'list_projects', 'update_project', 'delete_project', 'create_agent', 'list_agents', 'update_agent', 'delete_agent', 'list_issues', 'update_issue', 'get_task'], description: 'The management operation to run.' },
			name: { type: 'string', description: 'create_project / update_project: project name. create_agent / update_agent: agent name.' },
			root_path: { type: 'string', description: 'create_project / update_project: absolute path of the project directory on this machine.' },
			instruction: { type: 'string', description: 'create_project / update_project: project instruction appended after the agent instruction on every task; an empty string clears it on update. create_agent / update_agent: agent instruction; an empty string on update clears it.' },
			project_id: { type: 'string', description: 'update_project / delete_project: project id (UUID) from a list_projects call. list_issues: only issues of this project (defaults to the current project).' },
			agent_id: { type: 'string', description: 'update_agent / delete_agent: agent id (UUID) from a list_agents call.' },
			task_id: { type: 'string', description: 'get_task: task id (UUID), e.g. the run id returned by nontica_run_issue.' },
			issue_id: { type: 'string', description: 'update_issue: issue id (UUID) from a list_issues call.' },
			status: { type: 'string', description: 'list_issues: one of open / in_progress / in_review / done / cancelled. update_issue: the new status; only moves the server allows (e.g. in_review → done or open, done → open, open → cancelled) succeed.' },
			title: { type: 'string', description: 'update_issue: new issue title.' },
			description: { type: 'string', description: 'update_issue: new issue description; an empty string clears it.' },
			default_agent_id: { type: 'string', description: 'update_issue: agent id (UUID) that runs this issue by default; an empty string unsets it.' },
			auto_run: { type: 'boolean', description: 'update_issue: turn idle auto-run for this issue on (true) or off (false).' },
			model: { type: 'string', description: 'create_agent / update_agent: agent model selector; an empty string on update clears it.' },
			thinking_level: { type: 'string', description: 'create_agent / update_agent: one of off / minimal / low / medium / high / xhigh; an empty string on update clears it.' },
			max_concurrent_tasks: { type: 'integer', description: 'create_agent / update_agent: how many runs this agent may execute at once (≥ 1).' },
			followup_suggestions: { type: 'boolean', description: 'create_agent / update_agent: whether the agent proposes follow-up suggestions after a run.' },
			limit: { type: 'integer', description: 'list_issues: page size (server caps at 500).' },
			offset: { type: 'integer', description: 'list_issues: offset.' },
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
			case 'create_agent':
				return { content: [{ type: 'text', text: await createAgent(input) }], details: {}, isError: false };
			case 'list_agents':
				return { content: [{ type: 'text', text: await listAgents(input) }], details: {}, isError: false };
			case 'update_agent':
				return { content: [{ type: 'text', text: await updateAgent(input) }], details: {}, isError: false };
			case 'delete_agent':
				return { content: [{ type: 'text', text: await deleteAgent(input) }], details: {}, isError: false };
			case 'list_issues':
				return { content: [{ type: 'text', text: await listIssues(input) }], details: {}, isError: false };
			case 'update_issue':
				return { content: [{ type: 'text', text: await updateIssue(input) }], details: {}, isError: false };
			case 'get_task':
				return { content: [{ type: 'text', text: await getTask(input) }], details: {}, isError: false };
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
