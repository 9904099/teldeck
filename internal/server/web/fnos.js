import { TrimApp } from '/trim-app-sdk.js';

const sdk = new TrimApp();

window.chooseFnosDirectory = async function chooseFnosDirectory() {
  if (sdk.isStandaloneWeb === true) {
    throw new Error('请从飞牛桌面打开本应用后选择目录；公网独立页面只能使用已授权目录。');
  }
  const result = await sdk.pickSharedFile({
    title: '选择 Telegram 下载目录',
    okText: '授权并选择',
    creatable: true,
  });
  if (!result || result.code !== 0) {
    throw new Error(result?.msg || '飞牛目录授权未完成');
  }
  const paths = Array.isArray(result.data) ? result.data : [];
  if (paths.length !== 1 || typeof paths[0] !== 'string') {
    throw new Error('飞牛目录选择结果无效');
  }
  return paths[0];
};
