import type { Run, Ticket, TicketKey } from '../types'

const REF = String.raw`#?\d+|[A-Z][A-Z0-9]*-\d+`
const TASK_SUBJECT = new RegExp(`^(${REF}): *(.+)$`)
const AGENT_DESCRIPTION = new RegExp(`^(implement|merge) (${REF})(?![\\w-])`, 'i')

const keyOf = (ref: string): TicketKey =>
  // SAFETY: the brand's one constructor; every spelling of a reference is normalised here.
  ref.replace(/^#?0*(?=\d)/, '').toUpperCase() as TicketKey

type ListedTask = {
  id: string
  subject: string
  status: Ticket['status']
  blockedBy: readonly string[]
}

/** Keeps the tasks whose subject reads `<ref>: <title>`; the others are not tickets. */
export const ticketsOf = (tasks: readonly ListedTask[]): Ticket[] =>
  tasks.flatMap(task => {
    const [, ref, title] = TASK_SUBJECT.exec(task.subject) ?? []
    if (ref === undefined || title === undefined) return []
    return [
      { taskId: task.id, key: keyOf(ref), ref, title, status: task.status, blockedBy: [...task.blockedBy] },
    ]
  })

/** Reads the ticket and role out of an Agent call's description, e.g. `implement 07`. */
export const assignmentOf = (description: string): Pick<Run, 'key' | 'role'> | undefined => {
  const [, role, ref] = AGENT_DESCRIPTION.exec(description) ?? []
  if (role === undefined || ref === undefined) return undefined
  return { key: keyOf(ref), role: role.toLowerCase() === 'merge' ? 'merge' : 'implement' }
}

/** True when `after` shares no ticket with `before`: another spec has started. */
export const isNewSpec = (before: readonly Ticket[], after: readonly Ticket[]): boolean => {
  const known = new Set(before.map(ticket => `${ticket.taskId} ${ticket.title}`))
  return before.length > 0 && after.length > 0 && !after.some(ticket => known.has(`${ticket.taskId} ${ticket.title}`))
}

export type ActiveRow = {
  ticket: Ticket
  label: 'building' | 'built' | 'merging' | 'merged' | 'in progress'
  /** Set while an agent is running. */
  startedAt?: number
}
export type FailedRow = { ticket: Ticket; label: string }
export type BlockedRow = { ticket: Ticket; after: string[] }

export type Board = {
  total: number
  failed: FailedRow[]
  active: ActiveRow[]
  /** Unblocked, but no agent has picked it up. */
  ready: Ticket[]
  /** Waits only on tickets that are themselves unblocked. */
  next: BlockedRow[]
  later: Ticket[]
  done: Ticket[]
}

const RUNNING_LABEL = { implement: 'building', merge: 'merging' } as const
const COMPLETED_LABEL = { implement: 'built', merge: 'merged' } as const

export const boardOf = (tickets: readonly Ticket[], runs: readonly Run[]): Board => {
  const board: Board = { total: tickets.length, failed: [], active: [], ready: [], next: [], later: [], done: [] }
  const unfinished = new Map(
    tickets.filter(ticket => ticket.status !== 'completed').map(ticket => [ticket.taskId, ticket]),
  )
  const blockersOf = (ticket: Ticket): Ticket[] =>
    ticket.blockedBy.flatMap(id => unfinished.get(id) ?? [])

  for (const ticket of tickets) {
    const run = runs.findLast(one => one.key === ticket.key)
    // A running agent outranks a completed task: follow-up work reopens the ticket.
    if (run?.status === 'running') {
      board.active.push({ ticket, label: RUNNING_LABEL[run.role], startedAt: run.startedAt })
      continue
    }
    if (ticket.status === 'completed') {
      board.done.push(ticket)
      continue
    }
    if (run?.status === 'completed') {
      board.active.push({ ticket, label: COMPLETED_LABEL[run.role] })
      continue
    }
    if (run !== undefined) {
      board.failed.push({ ticket, label: `${run.role} ${run.status}` })
      continue
    }
    if (ticket.status === 'in_progress') {
      board.active.push({ ticket, label: 'in progress' })
      continue
    }
    const blockers = blockersOf(ticket)
    if (blockers.length === 0) board.ready.push(ticket)
    else if (blockers.every(blocker => blockersOf(blocker).length === 0))
      board.next.push({ ticket, after: blockers.map(blocker => blocker.ref) })
    else board.later.push(ticket)
  }
  return board
}

/** One line for the status bar, or undefined when there is nothing left to follow. */
export const summaryOf = (board: Board): string | undefined => {
  if (board.done.length === board.total) return undefined
  const counts = [
    `${board.done.length}/${board.total} done`,
    `${board.active.length} active`,
    ...(board.ready.length > 0 ? [`${board.ready.length} ready`] : []),
    ...(board.failed.length > 0 ? [`${board.failed.length} failed`] : []),
  ]
  return counts.join(', ')
}

/** Lists references with runs of three or more joined: `01-05, 18`. */
export const compactRefs = (tickets: readonly Ticket[]): string => {
  const groups: Ticket[][] = []
  for (const ticket of tickets) {
    const group = groups.at(-1)
    const last = group?.at(-1)
    if (group !== undefined && last !== undefined && Number(ticket.key) === Number(last.key) + 1) group.push(ticket)
    else groups.push([ticket])
  }
  return groups
    .flatMap(group => {
      const refs = group.map(ticket => ticket.ref)
      return refs.length < 3 ? refs : [`${refs[0]}-${refs.at(-1)}`]
    })
    .join(', ')
}

export const elapsed = (ms: number): string => {
  const minutes = Math.floor(ms / 60_000)
  if (minutes < 1) return '<1m'
  if (minutes < 60) return `${minutes}m`
  return `${Math.floor(minutes / 60)}h ${String(minutes % 60).padStart(2, '0')}m`
}
