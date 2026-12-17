// Bucket labels are local calendar values. UTC arithmetic keeps the viewer's
// timezone and daylight-saving rules out of axis spacing and zero filling.
const day = 86400000

export function periodIndex(unit: string, key: string) {
  const year = Number(key.slice(0, 4))
  switch (unit) {
    case 'year':
      return year
    case 'quarter':
      return year * 4 + Number(key.slice(-1)) - 1
    case 'month':
      return year * 12 + Number(key.slice(5)) - 1
    case 'week':
      return (Date.parse(key) / day - 4) / 7
    case 'day':
      return Date.parse(key) / day
    case 'hour':
      return Date.parse(key + 'Z') / 3600000
    case 'minute':
      return Date.parse(key + 'Z') / 60000
    default:
      return NaN
  }
}

export function periodLabel(unit: string, index: number) {
  switch (unit) {
    case 'year':
      return String(index).padStart(4, '0')
    case 'quarter':
      return String(Math.floor(index / 4)).padStart(4, '0') + '-Q' + ((index % 4) + 1)
    case 'month':
      return (
        String(Math.floor(index / 12)).padStart(4, '0') +
        '-' +
        String((index % 12) + 1).padStart(2, '0')
      )
    case 'week':
      return new Date((index * 7 + 4) * day).toISOString().slice(0, 10)
    case 'day':
      return new Date(index * day).toISOString().slice(0, 10)
    default:
      return new Date(index * (unit === 'hour' ? 3600000 : 60000)).toISOString().slice(0, 16)
  }
}
