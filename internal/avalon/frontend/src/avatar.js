// Avatar identity is a filename. The current user's filename is stored beside
// userId/userPsw in localStorage. SVG contents are cached separately so an
// avatar asset is only requested when that file is not already available.

const ctx = require.context('@/assets/avatars/', false, /\.svg$/)

// Stable, sorted list of avatar file names, e.g. "demon-devil-halloween-lucifer-satan.svg".
export const AVATARS = [...ctx.keys()]
  .map(k => k.replace(/^\.\//, ''))
  .sort()

const CURRENT_AVATAR_KEY = 'avalon:avatar'

function isValidAvatar (file) {
  return Boolean(file && AVATARS.includes(file))
}

export function randomAvatar () {
  return AVATARS[Math.floor(Math.random() * AVATARS.length)] || ''
}

export function getMyAvatar () {
  const stored = localStorage.getItem(CURRENT_AVATAR_KEY)
  if (isValidAvatar(stored)) return stored

  const picked = randomAvatar()
  if (picked) localStorage.setItem(CURRENT_AVATAR_KEY, picked)
  return picked
}

export function setMyAvatar (file) {
  if (isValidAvatar(file)) localStorage.setItem(CURRENT_AVATAR_KEY, file)
}

// Let the browser apply the image response's cache lifetime.
export function avatarUrl(file) {
  const safeFile = isValidAvatar(file) ? file : AVATARS[0]
  if (!safeFile) return ''
  return ctx('./' + safeFile)
}
