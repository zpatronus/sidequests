const thresholds=new Map([
  ['base',1000],['sign',1000],['hr',10000],
  ['bonusBase',1000],['fundBase',1000],['socialBase',1000],
]);

export function attachMoneyHint(input,key) {
  const limit=thresholds.get(key);
  if(!limit)return;
  const hint=document.createElement('span');
  hint.className='money-hint';
  input.closest('.field').append(hint);
  function refresh(){
    const raw=input.value.normalize('NFKC').trim();
    const value=Number(raw);
    hint.hidden=!/^(?:\d+\.?\d*|\.\d+)$/.test(raw)||!(value>0&&value<limit);
    hint.replaceChildren();
    if(hint.hidden)return;
    hint.append('按 '+value+' 元算，改为');
    for(const [unit,scale] of [['k',1000],['w',10000]]){
      const button=document.createElement('button');
      button.type='button';
      button.textContent=value+unit;
      button.title=(value*scale).toLocaleString('zh-CN')+' 元';
      button.onclick=()=>{
        input.value=raw+unit;
        input.dispatchEvent(new Event('input',{bubbles:true}));
        input.dispatchEvent(new Event('change',{bubbles:true}));
        input.focus();
      };
      hint.append(button);
    }
  }
  input.addEventListener('input',refresh);
  refresh();
}
