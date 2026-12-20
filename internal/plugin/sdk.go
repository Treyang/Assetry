package plugin

// HostSDKJS 为插件页同源加载的标准 Host SDK（assetry-plugin://<id>/__host/sdk.js）。
const HostSDKJS = `'use strict';(function(){var handlers={},ctx={theme:'light',locale:'zh-CN',visible:true};
function rpc(m,p){return fetch('/__host/v1/rpc',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({method:m,params:p||{}})}).then(function(r){return r.json().catch(function(){return{ok:false,error:{code:'host_unavailable',message:'RPC 响应不可解析'}};}).then(function(b){if(!b||b.ok!==true){var err=(b&&b.error)||{code:'host_unavailable',message:'未知错误'},e=new Error(err.message||err.code);e.code=err.code;throw e;}return b.result;});});}
function emit(n,p){if((n==='context'||n==='theme')&&p){if(typeof p==='object'){for(var k in p){if(Object.prototype.hasOwnProperty.call(p,k))ctx[k]=p[k];}}else if(n==='theme'&&typeof p==='string')ctx.theme=p;}var l=handlers[n]||[];for(var i=0;i<l.length;i++){try{l[i](p);}catch(e){}}}
window.addEventListener('assetry:event',function(ev){var d=ev&&ev.detail;if(d&&d.name)emit(d.name,d.payload);});
window.addEventListener('message',function(ev){var d=ev&&ev.data;if(d&&d.__assetryEvent&&d.name)emit(d.name,d.payload);});
document.addEventListener('visibilitychange',function(){ctx.visible=!document.hidden;emit('visibility',{visible:ctx.visible});});
window.assetry={
  host:{info:function(){return rpc('host.info',{}).then(function(i){if(i&&typeof i==='object'){if(i.theme)ctx.theme=i.theme;if(i.locale)ctx.locale=i.locale;if(i.hostVersion)ctx.hostVersion=i.hostVersion;}return i;});}},
  context:function(){return Object.assign({},ctx);},
  on:function(n,h){(handlers[n]=handlers[n]||[]).push(h);return function(){var l=handlers[n]||[],i=l.indexOf(h);if(i>=0)l.splice(i,1);};},
  kv:{get:function(k){return rpc('kv.get',{key:k});},set:function(k,v,r){var p={key:k,value:v};if(typeof r==='number')p.ifRevision=r;return rpc('kv.set',p);},delete:function(k){return rpc('kv.delete',{key:k});},list:function(pf){return rpc('kv.list',{prefix:pf||''});},transact:function(ops,r){var p={ops:ops};if(typeof r==='number')p.ifRevision=r;return rpc('kv.transact',p);}},
  assets:{search:function(q){return rpc('assets.search',q||{});},get:function(u){return rpc('assets.get',{uid:u});},readText:function(u){return rpc('assets.readText',{uid:u});},mediaUrl:function(u,rt){return'/__media/'+(rt==='thumb'?'thumb':'item')+'/'+encodeURIComponent(u);},createText:function(q){return rpc('assets.createText',q||{});},updateText:function(q){return rpc('assets.updateText',q||{});}},
  ui:{toast:function(t){return rpc('ui.toast',{text:t});},openItem:function(u){return rpc('ui.openItem',{uid:u});},openSidebarPage:function(id){return rpc('ui.openSidebarPage',{pageId:id});},close:function(){return rpc('ui.close',{});},resize:function(h){return rpc('ui.resize',{height:h});}},
  notch:{setBadge:function(k,c){return rpc('notch.setBadge',{key:k,count:c});},setSummary:function(k,s,pr){var p={key:k,summary:s};if(typeof pr==='number')p.progress=pr;return rpc('notch.setSummary',p);}}
};})();`
