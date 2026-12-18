// Android 版的兼容层。
// 前端是按 Wails v2 的调用约定打包的，这里用 Wails v3 的运行时模拟出同样的
// window.go / window.runtime，前端产物因此不用重新打包。
import { Call, Events } from '/wails/runtime.js';
import { SERVICE } from '/service.js';

// v3 按名调用后端方法，名字是“包路径.类型名.方法名”。前缀 SERVICE 由程序启动时算出来放在
// /service.js 里，不在这里写死：以共享库方式编译时包路径和 go.mod 里的模块路径不一样。
const METHODS = [
  'StartScan',
  'StopScan',
  'StartRegionSpeedTest',
  'StartFullSpeedTest',
  'StopSpeedTest',
  'ExportResults',
];

window.go = {
  main: {
    App: Object.fromEntries(METHODS.map((name) => [name, (...args) => Call.ByName(SERVICE + name, ...args)])),
  },
};

// 页面登记的监听函数 -> v3 的注销函数
const offs = new Map();

function on(name, callback, maxCallbacks) {
  const off = Events.OnMultiple(name, (event) => {
    // v2 把事件参数逐个传给监听函数，v3 把它们打包在 event.data 里
    const data = Array.isArray(event.data) ? event.data : event.data == null ? [] : [event.data];
    callback(...data);
  }, maxCallbacks);
  offs.set(callback, off);
  return callback;
}

window.runtime = {
  EventsOnMultiple: on,
  EventsOn: (name, callback) => on(name, callback, -1),
  EventsOff(name, ...callbacks) {
    if (callbacks.length === 0) {
      Events.Off(name);
      return;
    }
    for (const callback of callbacks) {
      const off = offs.get(callback);
      if (off) {
        off();
        offs.delete(callback);
      }
    }
  },
};

// WebView 在页面失焦时会拒绝 navigator.clipboard.writeText，“复制 IP”按钮会因此没反应，
// 这里换成带兜底的写法。
const nativeWriteText = navigator.clipboard && navigator.clipboard.writeText.bind(navigator.clipboard);

async function copyText(text) {
  try {
    if (!nativeWriteText) throw new Error('clipboard API unavailable');
    await nativeWriteText(text);
  } catch {
    const textarea = document.createElement('textarea');
    textarea.value = text;
    textarea.style.position = 'fixed';
    textarea.style.opacity = '0';
    document.body.appendChild(textarea);
    textarea.select();
    document.execCommand('copy');
    textarea.remove();
  }
}
Object.defineProperty(navigator, 'clipboard', { value: { writeText: copyText }, configurable: true });
