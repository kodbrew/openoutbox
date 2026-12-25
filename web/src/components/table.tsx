import type { ReactNode } from 'react'
import { cn } from '@/lib/utils'
import { Bar, BadgeBar } from './ui/misc'

/*
 * One table for every width. When the table's own container is narrower than 42rem (a phone, or a narrow column of a
 * wide page) each row becomes a card: the title cell and the status cell on the first line, every other cell on its own
 * line with its label, the actions last. Nothing is hidden and nothing is cut: a page never needs a second, mobile-only
 * copy of its rows. The container decides, not the screen, so a table beside a sidebar adapts too.
 */

export function Table({ children, className }: { children: ReactNode; className?: string }) {
  return (
    <div className={cn('@container/table overflow-x-auto', className)}>
      {/* The roles are explicit because browsers drop a table's own roles when its display changes. */}
      <table
        role="table"
        className="w-full border-collapse text-[13.5px] @max-2xl/table:block @max-2xl/table:[&>tbody]:block @max-2xl/table:[&>thead]:sr-only"
      >
        {children}
      </table>
    </div>
  )
}

export function Th({ children, className }: { children?: ReactNode; className?: string }) {
  return (
    <th
      role="columnheader"
      className={cn('border-b border-rule px-4 py-2 text-left text-xs font-medium whitespace-nowrap text-muted', className)}
    >
      {children}
    </th>
  )
}

/**
 * What a cell is in a card. `title` is what the row is about and `status` its state: both are on the first line and
 * have no label. `actions` is the row's buttons and links. Every other cell needs the label of its column.
 */
type CellKind = { cell: 'title' | 'status' | 'actions'; label?: never } | { cell?: never; label: ReactNode }

const cellClass = {
  // A long name or address wraps instead of pushing the other columns out of the table's box.
  title: 'min-w-44 wrap-anywhere @max-2xl/table:order-1 @max-2xl/table:min-w-2/5 @max-2xl/table:flex-1 @max-2xl/table:text-left',
  status: '@max-2xl/table:order-2',
  field: '@max-2xl/table:order-3 @max-2xl/table:flex @max-2xl/table:basis-full @max-2xl/table:justify-between @max-2xl/table:gap-4',
  actions: '@max-2xl/table:order-4 @max-2xl/table:basis-full @max-2xl/table:pt-1',
}

export function Td({ children, className, cell, label }: { children?: ReactNode; className?: string } & CellKind) {
  return (
    <td
      role="cell"
      className={cn(
        'border-b border-rule px-4 py-2.5 align-middle',
        // In a card the row has the border and the padding, and a value wraps instead of being cut.
        '@max-2xl/table:block @max-2xl/table:w-auto @max-2xl/table:min-w-0 @max-2xl/table:max-w-none @max-2xl/table:overflow-visible @max-2xl/table:border-0 @max-2xl/table:p-0 @max-2xl/table:wrap-anywhere @max-2xl/table:whitespace-normal',
        // A value this row does not have takes no line, but stays a cell: a screen reader counts cells to find the header.
        '@max-2xl/table:has-[>div:empty]:sr-only',
        cellClass[cell ?? 'field'],
        className,
      )}
    >
      {label !== undefined && (
        // The column header still names the cell for a screen reader.
        <span aria-hidden="true" className="hidden shrink-0 font-sans text-xs leading-5 font-normal text-muted @max-2xl/table:block">
          {label}
        </span>
      )}
      <div className={cn('contents @max-2xl/table:block @max-2xl/table:min-w-0', !cell && '@max-2xl/table:text-right @max-2xl/table:[&>.flex]:justify-end')}>{children}</div>
    </td>
  )
}

export function Tr({ children, onClick, className }: { children: ReactNode; onClick?: () => void; className?: string }) {
  return (
    <tr
      role="row"
      onClick={onClick}
      className={cn(
        '[&:last-child>td]:border-b-0',
        '@max-2xl/table:flex @max-2xl/table:flex-wrap @max-2xl/table:items-start @max-2xl/table:gap-x-3 @max-2xl/table:gap-y-1.5 @max-2xl/table:border-b @max-2xl/table:border-rule @max-2xl/table:px-4 @max-2xl/table:py-3 @max-2xl/table:last:border-b-0',
        onClick && 'cursor-pointer hover:bg-wash/60',
        className,
      )}
    >
      {children}
    </tr>
  )
}

export interface SkeletonColumn {
  /** The real column header, so the header row does not change when data arrives. */
  label?: ReactNode
  /** The kind the page gives this column's cells, so the placeholder card has the same shape. */
  cell?: 'title' | 'status' | 'actions'
  /** Classes shared by the header and body cells, such as 'text-right' or 'w-16'. */
  className?: string
  /** Width of the text placeholder; 'none' leaves the cell empty. */
  bar?: string
  /** Width of a second, smaller line under the first (a key, an email). */
  sub?: string
  /** The cell holds a badge or a small control instead of plain text. */
  shape?: 'badge' | 'control'
}

/** A table with the page's real headers and placeholder rows of the same height as data rows. */
export function TableSkeleton({ columns, rows = 5, className }: { columns: SkeletonColumn[]; rows?: number; className?: string }) {
  return (
    <Table className={className}>
      <thead>
        <tr role="row">
          {columns.map((c, i) => (
            <Th key={i} className={c.className}>
              {c.label}
            </Th>
          ))}
        </tr>
      </thead>
      <tbody aria-busy="true">
        {Array.from({ length: rows }, (_, r) => (
          <Tr key={r}>
            {columns.map((c, i) => (
              <Td key={i} className={c.className} {...(c.cell ? { cell: c.cell } : { label: c.label ?? '' })}>
                {c.bar === 'none' ? null : c.shape === 'badge' ? (
                  <BadgeBar className={c.bar} />
                ) : (
                  <Bar className={cn(c.shape === 'control' && 'h-8 w-28 rounded-md align-middle', c.bar)} />
                )}
                {c.sub && (
                  <div className="mt-0.5 text-[12.5px]">
                    <Bar className={c.sub} />
                  </div>
                )}
              </Td>
            ))}
          </Tr>
        ))}
      </tbody>
    </Table>
  )
}
