/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { ChevronLeft, ChevronRight, Info, Search } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { Alert, AlertAction, AlertTitle } from '@/components/ui/alert'
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import { toIntlLocale } from '@/i18n/languages'
import { formatFixed } from '@/lib/format'

import { useBillingHistory } from '../hooks/use-billing-history'
import { OrderCard } from './order-card'

/**
 * The orders of the viewer, or of every user for an administrator, with a
 * search by order number.
 */
export function OrderHistoryList() {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const {
    records,
    total,
    page,
    pageSize,
    keyword,
    loading,
    loadFailed,
    completing,
    paymentsUnavailable,
    isAdmin,
    handlePageChange,
    handlePageSizeChange,
    handleSearch,
    handleCompleteOrder,
    refresh,
  } = useBillingHistory()

  const [confirmTradeNo, setConfirmTradeNo] = useState<string | null>(null)

  // A top-up order adds its amount to the balance. An order without an
  // amount is a plan order: completing it grants the plan.
  const confirmsPlanOrder =
    records.find((record) => record.trade_no === confirmTradeNo)?.amount === 0

  const totalPages = Math.ceil(total / pageSize)

  const handleConfirmComplete = async () => {
    if (confirmTradeNo) {
      const success = await handleCompleteOrder(confirmTradeNo)
      if (success) {
        setConfirmTradeNo(null)
      }
    }
  }

  return (
    <>
      <div className='min-h-0 space-y-3'>
        {/* Search and Filter Bar */}
        <div className='flex items-center gap-2'>
          <div className='relative flex-1'>
            <Search className='text-muted-foreground absolute start-3 top-1/2 h-4 w-4 -translate-y-1/2' />
            <Input
              placeholder={t('Search by order number...')}
              aria-label={t('Search by order number...')}
              value={keyword}
              onChange={(e) => handleSearch(e.target.value)}
              className='h-9 ps-10'
            />
          </div>
          <Select
            items={[
              { value: '10', label: t('10 / page') },
              { value: '20', label: t('20 / page') },
              { value: '50', label: t('50 / page') },
              { value: '100', label: t('100 / page') },
            ]}
            value={pageSize.toString()}
            onValueChange={(value) =>
              value !== null && handlePageSizeChange(Number.parseInt(value))
            }
          >
            <SelectTrigger className='h-9 min-w-[92px] sm:min-w-32'>
              <SelectValue />
            </SelectTrigger>
            <SelectContent alignItemWithTrigger={false}>
              <SelectGroup>
                <SelectItem value='10'>{t('10 / page')}</SelectItem>
                <SelectItem value='20'>{t('20 / page')}</SelectItem>
                <SelectItem value='50'>{t('50 / page')}</SelectItem>
                <SelectItem value='100'>{t('100 / page')}</SelectItem>
              </SelectGroup>
            </SelectContent>
          </Select>
        </div>

        {!loading && paymentsUnavailable && (
          <Alert>
            <Info />
            <AlertTitle className='font-normal'>
              {t(
                'Payment details could not be loaded. The orders are listed without them.'
              )}
            </AlertTitle>
            <AlertAction>
              <Button size='sm' variant='outline' onClick={refresh}>
                {t('Retry')}
              </Button>
            </AlertAction>
          </Alert>
        )}

        {/* Records List */}
        <div>
          {loading && (
            <div className='space-y-3'>
              {['first', 'second', 'third', 'fourth', 'fifth'].map(
                (placeholder) => (
                  <div
                    key={placeholder}
                    className='rounded-lg border p-3 sm:p-4'
                  >
                    <div className='flex items-start justify-between'>
                      <div className='flex-1 space-y-2'>
                        <Skeleton className='h-4 w-48' />
                        <Skeleton className='h-3 w-32' />
                      </div>
                      <Skeleton className='h-5 w-16' />
                    </div>
                    <div className='mt-3 grid grid-cols-2 gap-3 sm:grid-cols-3 sm:gap-4'>
                      <Skeleton className='h-3 w-full' />
                      <Skeleton className='h-3 w-full' />
                      <Skeleton className='h-3 w-full' />
                    </div>
                  </div>
                )
              )}
            </div>
          )}
          {!loading && loadFailed && (
            <ErrorState
              className='min-h-40'
              title={t('The order history could not be loaded.')}
              onRetry={refresh}
            />
          )}
          {!loading && !loadFailed && records.length === 0 && (
            <div className='text-muted-foreground flex min-h-40 flex-col items-center justify-center py-10 text-center'>
              <p className='text-sm font-medium'>
                {t('No billing records found')}
              </p>
              <p className='mt-1 text-xs'>
                {keyword
                  ? t('Try adjusting your search')
                  : t('Your transaction history will appear here')}
              </p>
            </div>
          )}
          {!loading && records.length > 0 && (
            <div className='space-y-3'>
              {records.map((record) => (
                <OrderCard
                  key={record.id}
                  record={record}
                  showUser={isAdmin}
                  action={
                    isAdmin &&
                    record.status === 'pending' && (
                      <Button
                        size='sm'
                        variant='outline'
                        onClick={() => setConfirmTradeNo(record.trade_no)}
                        disabled={completing}
                      >
                        {t('Complete Order')}
                      </Button>
                    )
                  }
                />
              ))}
            </div>
          )}
        </div>

        {/* Pagination */}
        {!loading && records.length > 0 && (
          <div className='flex flex-col items-center gap-3 border-t pt-4 sm:flex-row sm:items-center sm:justify-between'>
            <div className='text-muted-foreground text-xs sm:text-sm'>
              {t('Showing')} {formatFixed((page - 1) * pageSize + 1, 0, locale)}
              -{formatFixed(Math.min(page * pageSize, total), 0, locale)}{' '}
              {t('of')} {formatFixed(total, 0, locale)}
            </div>
            <div className='flex items-center gap-2'>
              <Button
                variant='outline'
                size='sm'
                onClick={() => handlePageChange(page - 1)}
                aria-label={t('Previous page')}
                disabled={page <= 1}
                className='h-8 w-8 p-0'
              >
                <ChevronLeft className='h-4 w-4 rtl:rotate-180' />
              </Button>
              <div className='text-muted-foreground flex items-center gap-1 text-sm'>
                <span className='font-medium'>
                  {formatFixed(page, 0, locale)}
                </span>
                <span>/</span>
                <span>{formatFixed(totalPages, 0, locale)}</span>
              </div>
              <Button
                variant='outline'
                size='sm'
                onClick={() => handlePageChange(page + 1)}
                aria-label={t('Next page')}
                disabled={page >= totalPages}
                className='h-8 w-8 p-0'
              >
                <ChevronRight className='h-4 w-4 rtl:rotate-180' />
              </Button>
            </div>
          </div>
        )}
      </div>

      {/* Confirm Complete Order Dialog */}
      <AlertDialog
        open={!!confirmTradeNo}
        onOpenChange={(open) => !open && setConfirmTradeNo(null)}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t('Complete Order')}</AlertDialogTitle>
            <AlertDialogDescription>
              {confirmsPlanOrder
                ? t(
                    'Are you sure you want to manually complete this order? The user will be granted the subscription plan the order is for.'
                  )
                : t(
                    'Are you sure you want to manually complete this order? The user will be credited with the corresponding quota.'
                  )}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={completing}>
              {t('Cancel')}
            </AlertDialogCancel>
            <AlertDialogAction
              onClick={handleConfirmComplete}
              disabled={completing}
            >
              {completing ? t('Processing...') : t('Confirm')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  )
}
