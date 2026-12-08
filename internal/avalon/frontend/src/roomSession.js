import { post } from './api'
import { setMyAvatar } from './avatar'

export const createOrJoinRoom = identity => post('/create_or_join_room/', identity)

export function saveSession ({ roomid, userid, userpsw, avatar }) {
  localStorage.setItem('avalon:roomId', roomid)
  localStorage.setItem('avalon:userId', userid)
  localStorage.setItem('avalon:userPsw', userpsw)
  setMyAvatar(avatar)
}

export const roomRoute = status => status === 'started' ? '/inroom' : '/waitingroom'
