/** 雾场保留整行自然翻卷；浅色通透、深色使用深蓝灰受光，避免泛白盖住表格。 */
const fragmentSource = `
precision highp float;
varying vec2 uv;
uniform float time;
uniform float dark;
// 三维网格坐标生成稳定随机值，动画只改变采样位置。
float hash(vec3 p) {
  p=fract(p*.3183099+vec3(.13,.27,.43));p*=17.;
  return fract(p.x*p.y*p.z*(p.x+p.y+p.z));
}
// 平滑插值相邻网格，避免雾团出现硬边。
float noise(vec3 p) {
  vec3 i=floor(p),f=fract(p);f=f*f*(3.-2.*f);
  return mix(mix(mix(hash(i),hash(i+vec3(1,0,0)),f.x),
    mix(hash(i+vec3(0,1,0)),hash(i+vec3(1,1,0)),f.x),f.y),
    mix(mix(hash(i+vec3(0,0,1)),hash(i+vec3(1,0,1)),f.x),
    mix(hash(i+vec3(0,1,1)),hash(i+vec3(1,1,1)),f.x),f.y),f.z);
}
// 不同尺度叠加，形成大团雾及内部细节。
float fbm(vec3 p) {
  float n=0.,a=.62;
  for(int i=0;i<4;i++){n+=a*noise(p);p=p*2.02+vec3(13.1,7.7,19.3);a*=.40;}
  return n;
}
// 扭曲采样域并错开各轴漂移，保留自然翻卷而非整片平移。
float density(vec3 p) {
  vec3 drift=vec3(time*.10,-time*.08,time*.20);
  float warp=fbm(p*.73+drift*.6);
  return smoothstep(.28,.72,fbm(p+vec3(warp*1.3,warp*.9,warp*.7)+drift));
}
// 沿深度累计受光与遮挡；不按边缘距离削弱中央雾气。
void main() {
  vec2 q=(uv-.5)*vec2(5.,1.);
  vec3 sum=vec3(0.);float transmission=1.;
  for(int i=0;i<14;i++) {
    float z=float(i)*.17;
    vec3 p=vec3(q*(1.+z*.07)*2.,z+time*.08);
    p.xy+=q*sin(z*1.1-time*.5)*.20;
    float d=density(p);
    float shadow=density(p+vec3(-.32,.42,-.24));
    float lit=clamp(.52+(d-shadow)*1.5,.12,1.);
    // 浅深外观分别配色，深色亮部也保持蓝灰，不把浅色白烟直接叠上去。
    vec3 lightColor=mix(vec3(.60,.75,.92),vec3(.94,.97,1.),lit);
    vec3 darkColor=mix(vec3(.10,.15,.22),vec3(.24,.34,.48),lit);
    vec3 color=mix(lightColor,darkColor,dark);
    float alpha=1.-exp(-d*.24);
    sum+=transmission*alpha*color;
    transmission*=1.-alpha;
  }
  float opacity=1.-transmission;
  // 流动疏密只随雾场变化，不与边框或中央位置绑定，避免整行始终被均匀涂亮。
  float pocket=smoothstep(.22,.62,fbm(vec3(q*.9,time*.12)));
  float presence=mix(.20,1.,pocket);
  gl_FragColor=vec4(sum/max(opacity,.001),opacity*presence*mix(.36,.48,dark));
}`;

/** 顶点覆盖离屏画布，实际九列布局由原有表格负责。 */
const vertexSource = `
attribute vec2 position;
varying vec2 uv;
// 将覆盖矩形映射为标准纹理坐标。
void main(){uv=position*.5+.5;gl_Position=vec4(position,0.,1.);}
`;

/** 活跃行共享一个 WebGL 上下文，避免多请求时触及浏览器上下文数量限制。 */
const targets = new Map<HTMLCanvasElement, CanvasRenderingContext2D>();
/** 最后一行卸载时释放共享渲染器及监听器。 */
let stopRenderer: (() => void) | undefined;
/** 减少动态效果时新加入的行也立即取得同一静态雾场。 */
let repaintRenderer: (() => void) | undefined;

/** 编译雾场着色器；失败交给初始化边界降级为静态主题底色。 */
function compile(gl: WebGLRenderingContext, type: number, source: string): WebGLShader {
  const shader = gl.createShader(type);
  if (!shader) throw new Error("无法创建雾场着色器");
  gl.shaderSource(shader, source);
  gl.compileShader(shader);
  if (!gl.getShaderParameter(shader, gl.COMPILE_STATUS)) {
    const message = gl.getShaderInfoLog(shader);
    gl.deleteShader(shader);
    throw new Error(message || "雾场着色器编译失败");
  }
  return shader;
}

/** 创建共享体积雾并同步到各行；隐藏窗口及减少动态效果时停止逐帧绘制。 */
function startRenderer(): () => void {
  const source = document.createElement("canvas");
  source.width = 960;
  source.height = 120;
  const context = source.getContext("webgl", { alpha: true, premultipliedAlpha: false, antialias: false });
  if (!context) return () => {};
  const gl = context;

  const shaders: WebGLShader[] = [];
  const program = gl.createProgram();
  const buffer = gl.createBuffer();
  /** 初始化失败和最后一行卸载均释放图形资源。 */
  function release(): void {
    if (buffer) gl.deleteBuffer(buffer);
    if (program) gl.deleteProgram(program);
    for (const shader of shaders) gl.deleteShader(shader);
    gl.getExtension("WEBGL_lose_context")?.loseContext();
  }
  try {
    if (!program || !buffer) throw new Error("无法创建雾场渲染资源");
    shaders.push(compile(gl, gl.VERTEX_SHADER, vertexSource));
    shaders.push(compile(gl, gl.FRAGMENT_SHADER, fragmentSource));
    for (const shader of shaders) gl.attachShader(program, shader);
    gl.linkProgram(program);
    if (!gl.getProgramParameter(program, gl.LINK_STATUS)) {
      throw new Error(gl.getProgramInfoLog(program) || "雾场着色器链接失败");
    }
  } catch (error) {
    release();
    console.warn("运行记录雾气降级为静态显示：", error);
    return () => {};
  }

  gl.useProgram(program);
  gl.bindBuffer(gl.ARRAY_BUFFER, buffer);
  gl.bufferData(gl.ARRAY_BUFFER, new Float32Array([-1,-1,1,-1,-1,1,-1,1,1,-1,1,1]), gl.STATIC_DRAW);
  const position = gl.getAttribLocation(program, "position");
  gl.enableVertexAttribArray(position);
  gl.vertexAttribPointer(position, 2, gl.FLOAT, false, 0, 0);
  gl.viewport(0, 0, source.width, source.height);
  const timeLocation = gl.getUniformLocation(program, "time");
  const darkLocation = gl.getUniformLocation(program, "dark");
  const reducedMotion = matchMedia("(prefers-reduced-motion: reduce)");
  const darkTheme = matchMedia("(prefers-color-scheme: dark)");
  let frame = 0;
  let previous = 0;
  let elapsed = 5;

  /** 一次生成雾场，各行使用不同局部及镜像，避免并发记录完全同步。 */
  function paint(): void {
    gl.uniform1f(timeLocation, elapsed);
    gl.uniform1f(darkLocation, darkTheme.matches ? 1 : 0);
    gl.drawArrays(gl.TRIANGLES, 0, 6);
    let index = 0;
    for (const [canvas, context] of targets) {
      context.clearRect(0, 0, canvas.width, canvas.height);
      context.save();
      if (index % 2) {
        context.translate(canvas.width, 0);
        context.scale(-1, 1);
      }
      context.drawImage(source, (index * 79) % 240, 0, 720, 120, 0, 0, canvas.width, canvas.height);
      context.restore();
      if (!canvas.dataset.mistReady) canvas.dataset.mistReady = "true";
      index++;
    }
  }
  /** 限制为约 30 帧；恢复可见时不补跑后台时间。 */
  function tick(now: number): void {
    if (!previous || now - previous >= 32) {
      if (previous) elapsed += Math.min((now - previous) / 1000, .15) * 5;
      previous = now;
      paint();
    }
    frame = requestAnimationFrame(tick);
  }
  /** 外观或可见性变化时重绘一帧，并依据系统偏好决定是否继续动画。 */
  function resume(): void {
    cancelAnimationFrame(frame);
    previous = 0;
    if (document.hidden) return;
    paint();
    if (!reducedMotion.matches) frame = requestAnimationFrame(tick);
  }
  reducedMotion.addEventListener("change", resume);
  darkTheme.addEventListener("change", resume);
  document.addEventListener("visibilitychange", resume);
  repaintRenderer = paint;
  resume();
  return () => {
    cancelAnimationFrame(frame);
    reducedMotion.removeEventListener("change", resume);
    darkTheme.removeEventListener("change", resume);
    document.removeEventListener("visibilitychange", resume);
    release();
  };
}

/** 将装饰画布注册为活跃行背景；终态条件卸载时取消订阅并按需释放资源。 */
export function rowMist(canvas: HTMLCanvasElement): { destroy: () => void } {
  const context = canvas.getContext("2d");
  if (!context) return {
    /** 无绘图上下文时未注册资源，卸载无需清理。 */
    destroy() {},
  };
  canvas.width = 720;
  canvas.height = 120;
  targets.set(canvas, context);
  if (!stopRenderer) stopRenderer = startRenderer();
  else repaintRenderer?.();
  return {
    /** 移除当前行，最后一个订阅释放共享动画及图形上下文。 */
    destroy() {
      targets.delete(canvas);
      if (!targets.size) {
        stopRenderer?.();
        stopRenderer = undefined;
        repaintRenderer = undefined;
      }
    },
  };
}
