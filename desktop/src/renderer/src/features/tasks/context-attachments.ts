// Pure helpers for the dialogs' "context files" attachments. No JSX.
//
// A ContextAttachment is a file the user picked (absolute sourcePath on this
// machine) plus the relative `path` the server will store it under and its
// decoded size. Task-level files land in `<cwd>/.nontica/context/<task-id>/`
// (project-level ones stay in `<cwd>/.nontica/context/`, since 12-13); the base64
// body is kept by the dialog in a side map (never re-read from disk at submit).

export interface ContextAttachment {
  /** Absolute path on this machine (what readFileBase64 was called with). */
  sourcePath: string
  /** Relative path sent to the server; lands under `<cwd>/.nontica/context/<task-id>/`
   *  (project-level files: `<cwd>/.nontica/context/`). */
  path: string
  /** Decoded size in bytes. */
  size: number
}

/** Same cap as the server (maxContextFilesPerTask). */
export const MAX_CONTEXT_ATTACHMENTS = 20

// The renderer is sandboxed with no Node `path` module, and adding
// path-browserify would drag a polyfill into the bundle for two functions.
// Both separators are handled so a Windows cwd still works.

function toPosix(p: string): string {
  return p.split('\\').join('/')
}

function basename(p: string): string {
  const idx = Math.max(p.lastIndexOf('/'), p.lastIndexOf('\\'))
  return idx === -1 ? p : p.slice(idx + 1)
}

/** 附件 chip 上显示的文件名（相对 path 的最后一段）。对话页的 composer chip
 *  与历史气泡 chip 都用它，保证两处显示同一个名字。 */
export function attachmentName(p: string): string {
  return basename(p)
}

/** Strips a trailing separator so "/a/b/" and "/a/b" compare the same. */
function stripTrailingSep(p: string): string {
  return p.length > 1 && (p.endsWith('/') || p.endsWith('\\')) ? p.slice(0, -1) : p
}

/**
 * Relative target path for a picked file. Files under cwd keep their
 * sub-directory structure (cwd/a/b/c.md → a/b/c.md) so the agent sees the
 * same layout; anything else collapses to its basename — identical to the
 * CLI's `--context` rule (cmd/nontica/task.go readContextFiles), so the same
 * file lands in the same place whichever client attached it.
 */
export function attachmentTargetPath(sourcePath: string, cwd: string): string {
  const trimmed = stripTrailingSep(cwd.trim())
  if (trimmed === '') return toPosix(basename(sourcePath))
  const base = stripTrailingSep(toPosix(trimmed))
  const src = toPosix(sourcePath)
  // Case-sensitive prefix check is fine on Linux; on macOS/Windows a
  // user-picked path comes straight from the dialog with matching case.
  if (src.startsWith(base + '/')) {
    const rel = src.slice(base.length + 1)
    if (rel !== '' && !rel.split('/').some((segment) => segment === '..')) return rel
  }
  return toPosix(basename(sourcePath))
}

export interface MergeAttachmentsResult {
  attachments: ContextAttachment[]
  /** Files dropped because the list already had MAX_CONTEXT_ATTACHMENTS. */
  dropped: number
}

/**
 * Adds newly read files to the list, de-duplicating by target path (an
 * existing entry wins — re-adding the same path is a no-op, not a
 * replacement) and capping the total at maxCount. `incoming` order is kept.
 */
export function mergeAttachments(
  existing: readonly ContextAttachment[],
  incoming: readonly ContextAttachment[],
  { maxCount = MAX_CONTEXT_ATTACHMENTS }: { maxCount?: number } = {},
): MergeAttachmentsResult {
  const seen = new Set(existing.map((a) => a.path))
  const next = [...existing]
  let dropped = 0
  for (const file of incoming) {
    if (seen.has(file.path)) continue
    if (next.length >= maxCount) {
      dropped += 1
      continue
    }
    seen.add(file.path)
    next.push(file)
  }
  return { attachments: next, dropped }
}

/**
 * Turns a drop event's FileList into absolute paths via the preload bridge
 * (`webUtils.getPathForFile`, the only supported way on Electron ≥ 32).
 * Empty strings (file not backed by disk, e.g. dragged from a browser) are
 * dropped.
 */
export function pathsFromDrop(
  files: FileList | null | undefined,
  pathForFile: (file: File) => string,
): string[] {
  if (files === null || files === undefined) return []
  const out: string[] = []
  for (const file of Array.from(files)) {
    const path = pathForFile(file)
    if (path !== '') out.push(path)
  }
  return out
}

/** Sentinel for the "not picked yet" state of the required ProjectSelect
 *  (the kit Select swallows '' on the Radix path, like NO_AGENT). Lives here
 *  so both new-item dialogs share it without a dialog importing another
 *  dialog (12-03-remove-tasks-view moved it out of NewTaskDialog). */
export const NO_PROJECT = '__no_project__'
