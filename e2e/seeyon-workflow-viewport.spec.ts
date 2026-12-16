import { expect, test, type Locator, type Page } from "@playwright/test";
import { writeFile } from "node:fs/promises";
import { TestApiClient } from "./fixtures";
import { recoveryRequest } from "./fixtures/workflow-recovery-runtime";

test.skip(process.env.MULTICA_RUN_WORKFLOW_VIEWPORT !== "1", "Uses an isolated LDAP workspace");
test.use({ locale: "en-US", channel: process.env.MULTICA_E2E_BROWSER_CHANNEL, viewport: {width:1440,height:900} });

async function transform(canvas: Locator) {
  return canvas.locator(".react-flow__viewport").evaluate(el => {
    const m = new DOMMatrixReadOnly(getComputedStyle(el).transform);
    return {x:m.e, y:m.f, zoom:m.a};
  });
}
async function wheel(page: Page, canvas: Locator, delta: number) {
  await canvas.scrollIntoViewIfNeeded();
  const bounds = (await canvas.boundingBox())!;
  await page.mouse.move(bounds.x + bounds.width * .5, bounds.y + bounds.height * .48);
  await page.mouse.wheel(0, delta);
}
async function scrollPosition(anchor:Locator) {
  return anchor.evaluate(el => {
    const positions = [];
    for(let x:HTMLElement|null=el.parentElement; x; x=x.parentElement)
      if(x.scrollHeight>x.clientHeight && /auto|scroll/.test(getComputedStyle(x).overflowY))positions.push(x.scrollTop);
    return positions;
  });
}

test("address-book parent and editable workflow use wheel zoom, a real dialog and reversible editing", async ({page,baseURL}, info) => {
  test.setTimeout(200_000);
  const origin=baseURL!,slug=process.env.MULTICA_NODE_COLLAB_WORKSPACE!, commit=process.env.MULTICA_NODE_COLLAB_EXPECTED_COMMIT!;
  expect(["localhost","127.0.0.1"]).toContain(new URL(origin).hostname);
  expect((await (await page.request.get(origin+"/health")).json()).commit).toBe(commit);
  expect((await (await page.request.get(origin+"/build-info.json")).json()).source_commit).toBe(commit);
  expect((await (await page.request.get(origin+"/api/config")).json()).auth_provider).toBe("ldap");
  const api=new TestApiClient();
  const login=await api.loginLDAP("admin","admin",{waitForRateLimit:true});
  const workspace=(await api.getWorkspaces()).find(w=>w.slug===slug)!;
  api.setWorkspaceId(workspace.id);api.setWorkspaceSlug(slug);
  const request=(path:string,method="GET",body?:unknown)=>recoveryRequest(api,path,method,body);
  const stamp=Date.now().toString(36);
  const title="通讯录画布 "+stamp;
  const project=await api.createProject(title);
  const parent=await request("/api/issues","POST",{title,project_id:project.id,description:Array.from({length:48},(_,i)=>"通讯录范围验收事项 "+(i+1)).join("\n\n")});
  const base="/api/seeyon/workflows";
  const graph={
    nodes:["范围确认","前端实现","后端实现","验收"].map((label,i)=>({
      id:"n"+i,title:label,description:"Check the selected department",position:{x:[0,380,380,760][i],y:[150,0,300,150][i]},
      assignee:{type:"member",id:login.user.id},requires_confirmation:true,
    })),
    edges:[[0,1],[0,2],[1,3],[2,3]].map(([a,b])=>({id:"e"+a+b,source:"n"+a,target:"n"+b,kind:"dependency"})),
  };
  const ref=await request(base+"/references","POST",{name:title,graph,project_id:project.id,issue_id:parent.id});
  await request(base+"/references/"+ref.id+"/apply","POST",{version:ref.version});
  const template=await request(base+"/templates","POST",{name:title, graph});
  await page.goto(origin+"/login");
  async function signIn(){
    await page.locator("#ldap-username").fill("admin");await page.locator("#ldap-password").fill("admin");
    const response=page.waitForResponse(r=>new URL(r.url()).pathname==="/auth/ldap" && r.request().method()==="POST");
    await page.locator('button[form="ldap-login-form"]').click();return response;
  }
  let auth=await signIn();
  if(auth.status()===429){const wait=Number((await auth.allHeaders())["retry-after"]??60);await page.waitForTimeout((Number.isFinite(wait)?Math.max(1,wait):60)*1000+150);auth=await signIn();}
  expect(auth.status()).toBe(200);await expect(page).not.toHaveURL(/\/login/);
  await page.goto(origin+"/"+slug+"/issues/"+parent.id);
  const inline=page.getByTestId("workflow-execution-map");
  let canvas=inline.getByTestId("workflow-canvas");
  await expect(canvas.locator(".react-flow__node")).toHaveCount(4);
  // Mark the DOM element in the browser so replacement by a second graph fails the test.
  await canvas.evaluate(el=>el.setAttribute("data-live-viewport-proof","original"));
  const originalZoom=(await transform(canvas)).zoom;
  await wheel(page,canvas,-200);
  await expect.poll(async()=>(await transform(canvas)).zoom).toBeGreaterThan(originalZoom);
  const inlineWheelZoom = (await transform(canvas)).zoom;
  await inline.getByRole("combobox",{name:"Node details"}).selectOption("n2");
  await expect.poll(async()=>(await transform(canvas)).zoom).toBeCloseTo(1,2);
  await canvas.focus();await canvas.press("-");
  await expect.poll(async()=>(await transform(canvas)).zoom).toBeLessThan(.98);
  const opener=inline.getByRole("button",{name:"Enlarge graph",exact:true});
  await opener.scrollIntoViewIfNeeded();
  // Keep the whole opener visible, but start well away from scrollTop=0 so
  // a modal that resets the reader to the top cannot accidentally pass.
  const initialReadingOffset = await opener.evaluate(el => {
    for (let scroller: HTMLElement | null = el.parentElement; scroller; scroller = scroller.parentElement) {
      const max = scroller.scrollHeight - scroller.clientHeight;
      if (max < 15 || !/auto|scroll/.test(getComputedStyle(scroller).overflowY)) continue;
      const top = scroller.scrollTop + el.getBoundingClientRect().top - scroller.getBoundingClientRect().top;
      const offset = Math.min(max, top - 24);
      if (offset > 12) { scroller.scrollTop = offset; return scroller.scrollTop; }
    }
    return 0;
  });
  expect(initialReadingOffset).toBeGreaterThan(10);
  const before=await transform(canvas), scroll=await scrollPosition(opener);
  await opener.click();
  const enlarged=page.getByRole("dialog",{name:"Workflow graph"});
  canvas=enlarged.getByTestId("workflow-canvas");
  await expect(canvas).toHaveAttribute("data-live-viewport-proof","original");
  await expect(page.getByTestId("workflow-canvas")).toHaveCount(1);
  await expect(enlarged.getByRole("combobox",{name:"Node details"})).toHaveValue("n2");
  await expect.poll(async()=>(await canvas.boundingBox())!.height).toBeGreaterThan(450);
  await canvas.focus();await canvas.press("0");
  const largeZoom=(await transform(canvas)).zoom;
  await wheel(page,canvas,-180);await expect.poll(async()=>(await transform(canvas)).zoom).toBeGreaterThan(largeZoom);
  const enlargedWheelZoom = (await transform(canvas)).zoom;
  await enlarged.screenshot({path:info.outputPath("01-inline-graph-enlarged.png")});
  await page.keyboard.press("Escape");
  await expect(enlarged).toBeHidden();
  canvas=inline.getByTestId("workflow-canvas");
  await expect(canvas).toHaveAttribute("data-live-viewport-proof","original");
  await expect.poll(async()=>{const m=await transform(canvas);return Math.abs(m.zoom-before.zoom)<.015 && Math.abs(m.x-before.x)<2 && Math.abs(m.y-before.y)<2;}).toBe(true);
  await expect(opener).toBeFocused();expect(await scrollPosition(opener)).toEqual(scroll);
  await opener.click();
  await enlarged.getByRole("button",{name:"Restore graph size",exact:true}).click();
  await expect(enlarged).toBeHidden();await expect(opener).toBeFocused();

  await page.goto(origin+"/"+slug+"/settings?tab=workflow-orchestration&workflowTemplate="+template.id);
  const editor=page.getByRole("dialog").first();
  await editor.getByRole("combobox",{name:"Node details"}).selectOption("n2");
  const input=editor.getByRole("textbox",{name:/^Title/});
  await expect(input).toHaveValue("后端实现");
  await input.fill("后端范围验收");
  const enter=editor.getByRole("button",{name:"Fullscreen editor",exact:true});
  await enter.click();
  await expect(input).toHaveValue("后端范围验收");
  const editorCanvas=editor.getByTestId("workflow-canvas"), z=(await transform(editorCanvas)).zoom;
  await wheel(page,editorCanvas,-160);await expect.poll(async()=>(await transform(editorCanvas)).zoom).toBeGreaterThan(z);
  const editorWheelZoom = (await transform(editorCanvas)).zoom;
  const mod=process.platform==="darwin"?"Meta":"Control";
  await editor.getByRole("button",{name:"Fit all nodes"}).focus();
  await page.keyboard.press(mod+"+z");await expect(input).toHaveValue("后端实现");
  await page.keyboard.press(mod+"+Shift+z");await expect(input).toHaveValue("后端范围验收");
  // A focused text box retains the browser's own one-character undo.
  await input.focus();
  await input.press("End");
  await input.pressSequentially("X");
  await expect(input).toHaveValue("后端范围验收X");
  await input.press(mod+"+z");
  await expect(input).toHaveValue("后端范围验收");

  await editor.getByRole("button",{name:"Fit all nodes"}).click();
  const dragged=editorCanvas.locator('.react-flow__node[data-id="n2"]');
  const nodePosition=()=>dragged.evaluate(el=>{
    const m=new DOMMatrixReadOnly(getComputedStyle(el).transform);
    return {x:m.e,y:m.f};
  });
  const priorPosition=await nodePosition();
  const handle=dragged.getByText("后端范围验收",{exact:true});
  const bounds=(await handle.boundingBox())!;
  const fromX=bounds.x+bounds.width/2,fromY=bounds.y+bounds.height/2;
  await page.mouse.move(fromX,fromY);await page.mouse.down();
  await page.mouse.move(fromX+46,fromY-26,{steps:12});await page.mouse.up();
  await expect.poll(async()=>Math.abs((await nodePosition()).x-priorPosition.x)).toBeGreaterThan(8);
  const movedPosition=await nodePosition();
  await editor.getByRole("button",{name:"Undo",exact:true}).click();
  await expect.poll(nodePosition).toEqual(priorPosition);
  await editor.getByRole("button",{name:"Redo",exact:true}).click();
  await expect.poll(nodePosition).toEqual(movedPosition);
  await page.keyboard.press("Escape");
  await expect(enter).toBeVisible();await expect(input).toHaveValue("后端范围验收");
  await expect(editor.getByRole("combobox",{name:"Node details"})).toHaveValue("n2");
  expect((await request(base+"/templates/"+template.id)).version).toBe(template.version);
  await writeFile(info.outputPath("viewport-evidence.json"),JSON.stringify({commit,parent:parent.id,template:template.id,inlineView:before,scroll,modalDOMRetained:true,selected:"n2",zoom:{inline:[originalZoom,inlineWheelZoom],enlarged:[largeZoom,enlargedWheelZoom],editor:[z,editorWheelZoom]},undoRedo:true,nativeInputUndo:true,drag:{before:priorPosition,after:movedPosition},editorUnpublished:true},null,2));
});
