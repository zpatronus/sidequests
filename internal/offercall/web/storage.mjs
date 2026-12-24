import {OFFER_VERSION} from './migrations.mjs';
import {cityName} from './cities.mjs';
export {cityName} from './cities.mjs';
import {cityCostReferences} from './data/city-costs.mjs';
import {amount,decode,defaults,encode,prefillNumbers} from './model.mjs';

const key='offer-desk-v1';
export const MAX_IMPORT_BYTES=4*1024*1024;
const MAX_IMPORT_OFFERS=100;

export async function readOfferImport(file) {
  if(file.size>MAX_IMPORT_BYTES)throw new Error('备份文件不能超过 4 MiB。');
  return decode(await file.text(),{maxOffers:MAX_IMPORT_OFFERS});
}
export function readSetting(name) {
  try {return localStorage.getItem(key+'-'+name);} catch {return null;}
}
export function writeSetting(name,value) {
  if(localStorage.getItem(key+'-'+name)===value)return;
  localStorage.setItem(key+'-'+name,value);
  if(name==='city-rent'||name==='city-living')markChanged();
}
function parseLocal(raw) {
  const data=JSON.parse(raw.replace(/^\uFEFF/,''));
  const offers=decode(data);
  return {data,offers};
}

export function loadOffers() {
  const raw=localStorage.getItem(key);
  if(raw===null)return [prefillNumbers({...defaults,id:'starter-offer'})];
  const {data,offers}=parseLocal(raw);
  if(data.version!==OFFER_VERSION)writeOffers(offers);
  return offers;
}

export function openLocalOffers() {
  try {
    return loadOffers();
  } catch(error) {
    const panel=document.createElement('main');
    panel.className='shell intro';
    const title=document.createElement('h1');
    title.textContent='无法打开本机存档';
    const message=document.createElement('p');
    message.textContent='请下载原始存档并刷新页面，检查浏览器版本和存储空间后重试。';
    panel.append(title,message);
    document.body.replaceChildren(panel);
    const raw=readRawOffers();
    if(raw!==null){
      const link=document.createElement('a');
      link.href=URL.createObjectURL(new Blob([raw],{type:'application/json'}));
      link.download='offer-desk-recovery.json';
      link.textContent='下载原始存档';
      panel.append(link);
    }
    throw error;
  }
}

function readRawOffers() {
  try {return localStorage.getItem(key);} catch {return null;}
}

export function appendSharedOffers(selected) {
  const raw=localStorage.getItem(key);
  const local=raw===null?[]:decode(raw);
  const imported=planOfferImport(local,selected,'append');
  try {
    writeOffers(imported.offers);
  } catch(error) {
    // The pending sync flag can fail after the records were written.
    if(localStorage.getItem(key)!==encode(imported.offers))throw error;
  }
  try {writeSetting('active',imported.active);} catch { /* The copies are already saved. */ }
}
export function writeOffers(offers) {
  const raw=localStorage.getItem(key);
  const data=encode(offers);
  if(raw===data)return;
  // A different tab may have installed a newer or unreadable save.
  if(raw!==null)parseLocal(raw);
  localStorage.setItem(key,data);
  try {
    markChanged();
  } catch(error) {
    if(raw===null)localStorage.removeItem(key);
    else localStorage.setItem(key,raw);
    throw error;
  }
}
function markChanged() {
  localStorage.setItem(key+'-cloud-pending',Date.now()+':'+Math.random());
  globalThis.window?.dispatchEvent(new Event('offer-call-change'));
}
export const cityCostFields=['rent','living'];
export const cityCostSettings={rent:'city-rent',living:'city-living'};

export function cityCostOverrides(field) {
  try {return new Map(Object.entries(JSON.parse(readSetting(cityCostSettings[field])||'{}')));}
  catch {return new Map();}
}
export function cityCostDefaults(overrides) {
  return Object.fromEntries(cityCostFields.map(field=>[
    field,new Map([...Object.entries(cityCostReferences).map(([city,reference])=>[city,String(reference[field])]),...(overrides ? Object.entries(overrides[field]??{}) : cityCostOverrides(field))]),
  ]));
}
export function cityCostChanges(offer,costs) {
  const city=cityName(offer.city);
  return cityCostFields.flatMap(field=>{
    const current=String(offer[field]??'').trim();
    const next=costs[field].get(city);
    if(next===undefined || (current && amount(current)===amount(next)))return [];
    return [{field,current,next}];
  });
}
export function applyCityCosts(offer,costs) {
  const city=cityName(offer.city);
  const defaults={};
  for(const field of cityCostFields){
    const value=offer[field];
    const cost=costs[field].get(city);
    if(cost!==undefined&&!String(value??'').trim())defaults[field]=cost;
  }
  return {...offer,...defaults};
}

export function planOfferImport(current,incoming,mode) {
  if(mode==='replace')return {offers:incoming,active:incoming[0].id};
  if(mode!=='append')throw new Error('请选择追加或替换。');
  if(current.length+incoming.length>MAX_IMPORT_OFFERS)throw new RangeError('追加后不能超过 100 份 Offer。可选择替换或导入较小的备份。');
  const occupied=new Set(current.map(offer=>offer.id));
  const reserved=new Set([...occupied,...incoming.map(offer=>offer.id)]);
  const appended=incoming.map(offer=>{
    if(!occupied.has(offer.id))return offer;
    let id=offer.id+'-import';
    for(let suffix=2;reserved.has(id);suffix++)id=offer.id+'-import-'+suffix;
    reserved.add(id);
    return {...offer,id};
  });
  return {offers:[...current,...appended],active:appended[0].id};
}
