/** A ticket reference with its spelling normalised, so `07`, `7` and `#7` match. */
export type TicketKey = string & { readonly __brand: 'TicketKey' }

export type Ticket = {
  taskId: string
  key: TicketKey
  /** The reference as the task spells it, e.g. `07` or `#123`. */
  ref: string
  title: string
  status: 'pending' | 'in_progress' | 'completed'
  /** Task ids, as the task list gives them. */
  blockedBy: string[]
}

/** One subagent's work on one ticket. */
export type Run = {
  agentId: string
  key: TicketKey
  role: 'implement' | 'merge'
  status: 'running' | 'completed' | 'failed' | 'stopped'
  startedAt: number
}

declare module 'claude-code' {
  interface PluginState {
    'ticket-board': {
      tickets: Shaped<Ticket[]>
      runs: Shaped<Run[]>
      now: number
    }
  }
}
