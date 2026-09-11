const {test}=require('node:test');
const assert=require('node:assert/strict');
const fs=require('node:fs');
const vm=require('node:vm');
const path=require('node:path');
const source=fs.readFileSync(path.join(__dirname,'../internal/server/web/app.js'),'utf8');
const block=source.slice(source.indexOf('// 代理列表只使用'),source.indexOf("$('#refresh-qr').onclick"));
function setup(api){
  function node(tag,text='',cls=''){return {tag,text,className:cls,children:[],value:'',append(...items){this.children.push(...items)},replaceChildren(...items){this.children=items},setAttribute(){},querySelector(){return button}}}
  const button=node('button'),elements={};
  const $=id=>elements[id]||(elements[id]=node('div'));
  const context=vm.createContext({$,node,api,enc:encodeURIComponent,notice(){},refreshAccountState:async()=>{},setInterval(){},setTimeout,clearTimeout,AbortController,document:{hidden:false},state:{view:'settings'}});
  vm.runInContext(block,context);
  return {context,$,button,run:code=>vm.runInContext(code,context)};
}

module.exports={setup,source};
