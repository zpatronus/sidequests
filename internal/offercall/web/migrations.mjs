export const OFFER_VERSION=3;

// Each step converts one version of the snapshot to the next.
const steps=new Map([
  // Compatible v1 snapshots already use the offers array and stable IDs.
  [1,save=>({...save,version:2})],
  [2,save=>({
    ...save,
    version:3,
    offers:save.offers.map(offer=>({
      ...offer,
      firstYearLeave:offer?.firstYearLeave??'0',
      secondYearLeave:offer?.secondYearLeave??'0',
    })),
  })],
]);

export function migrateSave(save) {
  if(save.version>OFFER_VERSION)throw Error('存档版本较新，请刷新页面后重试。');
  while(save.version!==OFFER_VERSION){
    const migrate=steps.get(save.version);
    if(!migrate)throw Error('无法识别存档版本。');
    save=migrate(save);
  }
  return save;
}
