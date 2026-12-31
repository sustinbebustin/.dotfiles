import type { AgentSpawnInput, On } from 'claude-code'
import { expect, mock, test } from 'claude-code/testing'

import { assignmentOf, boardOf, compactRefs, isNewSpec, ticketsOf } from '../hooks/board'
import type { Run, Ticket } from '../types'

type Task = { id: string; subject: string; status: Ticket['status']; blockedBy: string[] }

const task = (id: string, subject: string, blockedBy: string[] = [], status: Ticket['status'] = 'pending'): Task => ({
  id,
  subject,
  status,
  blockedBy,
})

const run = (description: string, status: Run['status']): Run => {
  const assignment = assignmentOf(description)
  if (assignment === undefined) throw new Error(`not an assignment: ${description}`)
  return { ...assignment, agentId: description, status, startedAt: 0 }
}

const PANE = {
  plugin: 'ticket-board',
  component: 'Pane',
  requestId: 'tickets',
  surface: 'terminal',
  props: {
    title: 'Tickets',
    isFocused: false,
    bodyColumns: 50,
    placement: 'dock',
    scroll: { offset: 0, bodyRows: 40 },
    view: {},
  },
} as const

/** Stands in for the engine beneath the mod, holding a task list the test edits. */
const engine = (on: On, tasks: Task[], isPlaced = true) => {
  const seen: { status?: string; opens: number; isImmediate?: boolean } = { opens: 0 }
  let isOpen = false
  const clock = mock.clock(on)
  on('session.start', (_, e) => ({ cwd: e.cwd }))
  on('command.register', (_, e) => {
    seen.isImmediate = e.immediate
    return { value: { command: 'board' } }
  })
  on('tool.list', () => ({ value: [] }))
  on('tool.call', { tool: 'TaskList' }, () => ({ result: { tasks } }))
  on('tool.call', { tool: 'TaskCreate' }, () => ({ result: { task: { id: '1', subject: '' } } }))
  on('ui.open', () => {
    seen.opens++
    isOpen = true
    return { value: isPlaced ? { isPlaced: true } : { isPlaced: false, reason: 'narrow' } }
  })
  on('ui.close', () => {
    isOpen = false
    return { value: undefined }
  })
  on('ui.panes', () => ({
    value: isOpen ? [{ id: 'tickets', title: 'Tickets', isShown: isPlaced, isFocused: false, isPlaced }] : [],
  }))
  on('ui.status', (_, e) => {
    seen.status = e.text
    return { value: undefined }
  })
  on('agent.spawn', (_, e) => ({ model: 'opus', agentId: `agent:${e.description}` }))
  on('agent.report', (_, e) => ({ text: e.text }))
  return { seen, clock }
}

const spawn = (description: string): AgentSpawnInput => ({
  tool_use_id: 't',
  prompt: 'x',
  description,
  subagentType: 'general-purpose',
  provider: { plugin: 'engine', tier: 'core' },
  parentModel: 'opus',
  background: true,
  fork: false,
})

const created = { tool: 'TaskCreate', subject: '', description: '' } as const

test('only tasks named "<ref>: <title>" are tickets', () => {
  const tickets = ticketsOf([
    task('1', '07: Lambda functions page'),
    task('2', '#123: Add login'),
    task('3', 'LGC-9: Rename column'),
    task('4', '3 things to clean up'),
    task('5', 'Code review'),
  ])
  expect(tickets.map(ticket => ticket.ref)).toEqual(['07', '#123', 'LGC-9'])
})

test('an agent description names its ticket however the number is spelled', () => {
  const [ticket] = ticketsOf([task('1', '07: Lambda functions page')])
  for (const description of ['implement 07', 'Implement #7', 'implement 7: lambda page'])
    expect(assignmentOf(description)).toEqual({ key: ticket?.key, role: 'implement' })
  expect(assignmentOf('merge 07')?.role).toBe('merge')
  expect(assignmentOf('implement review fixes')).toBeUndefined()
  expect(assignmentOf('Explore the codebase')).toBeUndefined()
})

test('each ticket lands in the section its blockers and agents put it in', () => {
  const tickets = ticketsOf([
    task('1', '01: Skeleton', [], 'completed'),
    task('2', '02: Shell', ['1'], 'in_progress'),
    task('3', '03: List', ['1'], 'in_progress'),
    task('4', '04: Overview', ['2', '3']),
    task('5', '05: Queues', ['4']),
    task('6', '06: Peek', ['1']),
    task('7', '07: Lambda', ['1'], 'in_progress'),
    task('8', '08: Detail', ['1'], 'in_progress'),
  ])
  const board = boardOf(tickets, [
    run('implement 02', 'completed'),
    run('merge 02', 'running'),
    run('implement 03', 'completed'),
    run('implement 07', 'failed'),
  ])
  expect(board.done.map(ticket => ticket.ref)).toEqual(['01'])
  expect(board.active.map(row => [row.ticket.ref, row.label])).toEqual([
    ['02', 'merging'],
    ['03', 'built'],
    ['08', 'in progress'],
  ])
  expect(board.failed.map(row => [row.ticket.ref, row.label])).toEqual([['07', 'implement failed']])
  expect(board.ready.map(ticket => ticket.ref)).toEqual(['06'])
  expect(board.next.map(row => [row.ticket.ref, row.after])).toEqual([['04', ['02', '03']]])
  expect(board.later.map(ticket => ticket.ref)).toEqual(['05'])
})

test('a retry replaces the failed run', () => {
  const tickets = ticketsOf([task('1', '01: Skeleton', [], 'in_progress')])
  const board = boardOf(tickets, [run('implement 01', 'failed'), run('implement 01', 'running')])
  expect(board.failed).toEqual([])
  expect(board.active.map(row => row.label)).toEqual(['building'])
})

test('references join into ranges only when consecutive', () => {
  const refs = ['01', '02', '03', '05', '06', '18']
  expect(compactRefs(ticketsOf(refs.map(ref => task(ref, `${ref}: t`))))).toBe('01-03, 05, 06, 18')
})

test('a list sharing no ticket with the last is a new spec', () => {
  const first = ticketsOf([task('1', '01: Skeleton')])
  expect(isNewSpec(first, ticketsOf([task('1', '01: Skeleton'), task('2', '02: Shell')]))).toBe(false)
  expect(isNewSpec(first, ticketsOf([task('1', '01: Another spec')]))).toBe(true)
  expect(isNewSpec([], first)).toBe(false)
})

test('the pane opens with the first ticket and follows its agent to the report', async ($, on) => {
  const { seen, clock } = engine(on, [task('1', '01: Skeleton'), task('2', '02: Shell', ['1'])])
  await $.session.start({ cwd: '/', surface: 'terminal', isInteractive: true })
  await $.tool.call(created)
  await $.tool.call(created)
  expect(seen.opens).toBe(1)
  expect(seen.status).toBeUndefined()

  const ui = await $.ui.mount(PANE)
  expect(await ui.find({ type: 'Text', text: /no agent yet/ })).toBeDefined()
  expect((await ui.find({ type: 'Text', text: /^after/ }))?.text).toBe('after 01')

  await $.agent.spawn(spawn('implement 01'))
  expect(await ui.find({ type: 'Text', text: /building <1m/ })).toBeDefined()
  await clock.advance(12 * 60_000)
  expect(await ui.find({ type: 'Text', text: /building 12m/ })).toBeDefined()
  await ui.unmount()
})

test('the status line stands in while the pane is out of sight', async ($, on) => {
  const { seen } = engine(on, [task('1', '01: Skeleton', [], 'completed'), task('2', '02: Shell')], false)
  await $.session.start({ cwd: '/', surface: 'terminal', isInteractive: true })
  await $.tool.call(created)
  expect(seen.status).toBe('1/2 done, 0 active, 1 ready')
  await $.agent.spawn(spawn('implement 02'))
  expect(seen.status).toBe('1/2 done, 1 active')
})

test('a stopped agent shows as failed until it is resumed', async ($, on) => {
  engine(on, [task('1', '01: Skeleton')])
  await $.session.start({ cwd: '/', surface: 'terminal', isInteractive: true })
  await $.tool.call(created)
  await $.agent.spawn(spawn('implement 01'))
  const agentId = 'agent:implement 01'
  const ui = await $.ui.mount(PANE)

  await $.agent.report({
    agentId,
    subagentType: 'general-purpose',
    provider: { plugin: 'engine', tier: 'core' },
    status: 'stopped',
    text: '',
  })
  expect(await ui.find({ type: 'Text', text: /implement stopped/ })).toBeDefined()

  await $.agent.spawn({ ...spawn('implement 01'), resume: { agentId } })
  expect(await ui.find({ type: 'Text', text: /implement stopped/ })).toBeUndefined()
  expect(await ui.find({ type: 'Text', text: /building/ })).toBeDefined()
  await ui.unmount()
})

test('/board toggles the pane mid-turn and prints nothing', async ($, on) => {
  const { seen } = engine(on, [task('1', '01: Skeleton')])
  await $.session.start({ cwd: '/', surface: 'terminal', isInteractive: true })
  expect(seen.isImmediate).toBe(true)
  await $.tool.call(created)
  const board = {
    command: 'board',
    args: '',
    origin: { kind: 'composer' },
    presentation: { isFullscreen: true, columns: 160 },
  } as const
  expect((await $.command.run(board)).text).toBeUndefined()
  expect(seen.status).toBe('0/1 done, 0 active, 1 ready')
  expect((await $.command.run(board)).text).toBeUndefined()
  expect(seen.status).toBeUndefined()
})

test('a session with no tickets opens nothing', async ($, on) => {
  const { seen } = engine(on, [task('1', 'Fix the build')])
  await $.session.start({ cwd: '/', surface: 'terminal', isInteractive: true })
  await $.tool.call(created)
  expect(seen.opens).toBe(0)
  expect(seen.status).toBeUndefined()
})
