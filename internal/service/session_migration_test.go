package service

import (
	"io/fs"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"nontica/pkg/db/migrations"
)

// Exercise the upgrade on pre-024 rows, without rolling back the test DB
// or relying on the latest generated Go models to match an older schema.
func TestExecutionSessionLegacyUpgrade(t *testing.T) {
	ctx := t.Context()
	tx, err := newTestPool(t).Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	exec := func(sql string) {
		t.Helper()
		if _, execErr := tx.Exec(ctx, sql); execErr != nil {
			t.Fatal(execErr)
		}
	}
	schema := pgx.Identifier{"legacy_" + uuid.NewString()}.Sanitize()
	exec("CREATE SCHEMA " + schema)
	exec("SET LOCAL search_path TO " + schema)
	apply := func(file string) {
		t.Helper()
		sql, readErr := migrations.FS.ReadFile(file)
		if readErr != nil {
			t.Fatal(readErr)
		}
		exec(string(sql))
	}
	files, err := fs.Glob(migrations.FS, "*.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if file >= "024_" {
			break
		}
		apply(file)
	}
	exec(`
INSERT INTO workspace(name) VALUES ('legacy');
INSERT INTO project(workspace_id,name,root_path) SELECT id,'project','/tmp' FROM workspace;
INSERT INTO agent_runtime(daemon_id,provider) VALUES('original','pi'),('new-default','pi');
INSERT INTO agent(workspace_id,name,runtime_id,model)
 SELECT w.id,'Nino',r.id,'pi-model' FROM workspace w,agent_runtime r WHERE r.daemon_id='new-default';
INSERT INTO conversation(workspace_id,project_id,agent_id,title)
 SELECT a.workspace_id,p.id,a.id,title FROM project p,agent a, (VALUES ('started'),('no-machine')) titles(title);
INSERT INTO issue(workspace_id,project_id,title,cwd,session_ref)
 SELECT a.workspace_id,p.id,'old','/tmp',jsonb_build_object(a.id::text,'issue-old.jsonl') FROM agent a,project p;
INSERT INTO task(workspace_id,project_id,agent_id,source,prompt,cwd,status,conversation_id,started_at,runtime_id)
 SELECT c.workspace_id,c.project_id,c.agent_id,'api','old','/tmp','completed',c.id,now(),r.id
 FROM conversation c,agent_runtime r WHERE c.title='started' AND r.daemon_id='original';
INSERT INTO task(workspace_id,project_id,agent_id,source,prompt,cwd,status,conversation_id)
 SELECT workspace_id,project_id,agent_id,'api','next','/tmp','queued',id FROM conversation WHERE title='started';`)
	for i := 0; i < 2; i++ {
		apply("024_execution_session.up.sql")
		var owners, unknown, queued int
		err = tx.QueryRow(ctx, `SELECT count(*),count(*) FILTER (WHERE s.runtime_id IS NULL),
 count(*) FILTER (WHERE r.daemon_id='original' AND t.target_runtime_id=r.id AND t.session_generation=1 AND t.model='pi-model')
 FROM execution_session s LEFT JOIN task t ON s.id=t.execution_session_id AND t.status='queued'
 LEFT JOIN agent_runtime r ON r.id=s.runtime_id WHERE s.provider='pi'`).Scan(&owners, &unknown, &queued)
		if err != nil || owners != 3 || unknown != 2 || queued != 1 {
			t.Fatalf("owners=%d unknown=%d queued on original=%d err=%v", owners, unknown, queued, err)
		}
		if i == 0 {
			apply("024_execution_session.down.sql")
		}
	}
}
