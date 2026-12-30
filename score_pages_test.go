package main

import (
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"
)

func TestScorePages(t *testing.T) {
	if os.Getenv("HNIE_SCORE_PAGES") != "1" {
		t.Skip("requires built frontend and Edge")
	}
	a, root, _ := testSite(t)
	mustContestExec(t, a.db, "INSERT INTO submissions(uid,problem,language,code,status) VALUES(2,'P1001','c','','Accepted')")
	mustContestExec(t, a.db, `INSERT INTO activities(kind,title,body,rule,start,end,public,password,class,teamSize,freeze,author) VALUES('contest','合成旧赛','','ACM',10,20,1,'','',1,0,'admin');
 INSERT INTO items(activity,problem,position) VALUES(1,'P1001',1);`)
	if err := a.scoreTick(); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(a.routes("../frontend/dist"))
	defer server.Close()
	cmd := exec.Command("node", "-e", `
const {chromium}=require('playwright-core')
async function main(){
 const browser=await chromium.launch({executablePath:process.env.OJ_BROWSER_EXE||'C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe'})
 try {
 const p=await browser.newPage()
 const url=process.env.SITE
 await p.context().addCookies([{url,name:'oj_session',value:process.env.TEST_SESSION}])
 const errors=[]
 p.on('pageerror',e=>errors.push(String(e)))
 for(const [path,word] of [['/','612'],['/rank?by=score','初学'],['/rank?by=contribution','贡献榜'],['/user/2','峰值'],['/admin/system/scores','期初普通'],['/admin/system/jplag','刷新状态'],['/admin/contest/add','查重'],['/admin/contest/list','赛后查重'],['/admin/contest/similarity/1','立即查重']]){
 await p.goto(url+path)
 try{await p.getByText(word,{exact:false}).first().waitFor({timeout:8000,state:'attached'})}
 catch{console.log(path,(await p.locator('body').innerText()).slice(0,450));errors.push(path)}
 console.log(path,word)
 if(path==='/'){await p.setViewportSize({width:390,height:844});await p.evaluate(()=>localStorage.setItem('darkMode','true'))}
 if(path==='/user/2'){
 if(await p.getAttribute('html','data-theme')!=='dark')errors.push('dark mode')
 await p.setViewportSize({width:1440,height:960})
 }
 if(path.endsWith('similarity/1')){
 await p.getByRole('button',{name:'立即查重'}).click({timeout:5000})
 await p.getByText(/等待评测|等待中/).first().waitFor({timeout:5000})
 }
 }
 if(errors.length)throw Error(errors.join(','))
 }finally{await browser.close()}
}
main().catch(e=>{console.error(e);process.exitCode=1})
`)
	cmd.Dir = "../frontend"
	cmd.Env = append(os.Environ(), "SITE="+server.URL, "TEST_SESSION="+root.token)
	out, err := cmd.CombinedOutput()
	t.Log(string(out))
	if err != nil {
		t.Fatal(err)
	}
}
