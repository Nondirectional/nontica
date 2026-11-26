// App log: line-buffered append to ~/.nontica/desktop.log plus a 500-line
// ring buffer for the renderer's log drawer. Sources get [server]/[daemon]/
// [migrate]/[app] prefixes; the same line goes to both sinks.

import { appendFile } from 'node:fs/promises'
import { RingLog, LineBuffer } from './supervisor-logic'
import { desktopLogPath } from './config'

export type LogSource = 'app' | 'server' | 'daemon' | 'migrate'

export class AppLog {
  private readonly buffers = new Map<LogSource, LineBuffer>()
  readonly ring: RingLog = new RingLog(500)

  /** Feed one stdout/stderr chunk from a child process. */
  child(source: LogSource, chunk: string): void {
    let buf = this.buffers.get(source)
    if (!buf) {
      buf = new LineBuffer()
      this.buffers.set(source, buf)
    }
    for (const line of buf.push(chunk)) this.write(source, line)
  }

  /** Flush the trailing partial line of a source (process exit). */
  endChild(source: LogSource): void {
    const buf = this.buffers.get(source)
    if (!buf) return
    const last = buf.flush()
    if (last !== null) this.write(source, last)
    this.buffers.delete(source)
  }

  /** Direct app-level line (supervisor events, errors). */
  app(text: string): void {
    this.write('app', text)
  }

  private write(source: LogSource, text: string): void {
    this.ring.append(`[${source}]`, text)
    void appendFile(desktopLogPath(), `[${source}] ${text}\n`, 'utf8').catch(() => {
      // Logging must never break the supervisor; drop IO errors.
    })
  }

  /** Tail for the renderer drawer, oldest first. */
  tail(n: number): { prefix: string; text: string }[] {
    return this.ring.tail(n)
  }
}
