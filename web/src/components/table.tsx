import type { ReactNode } from 'react'
import { cn } from '@/lib/utils'
import { Bar, BadgeBar } from './ui/misc'

export function Table({ children, className }: { children: ReactNode; className?: string }) {
  return (
    <div className={cn('overflow-x-auto', className)}>
      <table className="w-full border-collapse text-[13.5px]">{children}</table>
    </div>
  )
}

export function Th({ children, className }: { children?: ReactNode; className?: string }) {
  return (
    <th className={cn('border-b border-rule px-4 py-2 text-left text-xs font-medium whitespace-nowrap text-muted', className)}>
      {children}
    </th>
  )
}

export function Td({ children, className }: { children?: ReactNode; className?: string }) {
  return <td className={cn('border-b border-rule px-4 py-2.5 align-middle', className)}>{children}</td>
}

export function Tr({ children, onClick, className }: { children: ReactNode; onClick?: () => void; className?: string }) {
  return (
    <tr
      onClick={onClick}
      className={cn('[&:last-child>td]:border-b-0', onClick && 'cursor-pointer hover:bg-wash/60', className)}
    >
      {children}
    </tr>
  )
}

export interface SkeletonColumn {
  /** The real column header, so the header row does not change when data arrives. */
  label?: ReactNode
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
        <tr>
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
              <Td key={i} className={c.className}>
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
