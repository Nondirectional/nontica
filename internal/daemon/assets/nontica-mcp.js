// Unpacked by the nontica daemon into ~/.nontica/extensions/ and loaded by
// pi. The agent's MCP server configs arrive through the NONTICA_MCP_SERVERS
// environment variable (a JSON array [{name, config}, ...]); nothing here is
// user-authored.
export default function (pi) {
	const raw = process.env.NONTICA_MCP_SERVERS || '[]';
	// Do not expose the broker key to commands spawned after registration.
	delete process.env.NONTICA_MCP_SERVERS;
	let servers;
	try {
		servers = JSON.parse(raw);
	} catch (err) {
		throw new Error('nontica-mcp: NONTICA_MCP_SERVERS is not valid JSON: ' + (err && err.message));
	}
	if (!Array.isArray(servers)) throw new Error('nontica-mcp: NONTICA_MCP_SERVERS must be a JSON array');
	for (const entry of servers) {
		// The daemon serializes each config; exposure defaults to "direct"
		// there (pi's codemode default would hide the tools, and nontica
		// deliberately overrides it).
		pi.registerMcpServer(entry.name, entry.config);
	}
}