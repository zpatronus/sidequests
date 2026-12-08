const { defineConfig } = require('@vue/cli-service');
module.exports = defineConfig({
  publicPath: '/god-of-avalon/',
  outputDir: '../dist',
  transpileDependencies: [],
  devServer: {
    historyApiFallback: true,
    proxy: { '/god-of-avalon/api': { target: 'http://localhost:8080' } }
  },
  chainWebpack: config => {
    // Remove cache-loader
    config.module.rule('js').uses.delete('cache-loader');
    config.module.rule('ts').uses.delete('cache-loader');
    config.module.rule('vue').uses.delete('cache-loader');
  }
});
