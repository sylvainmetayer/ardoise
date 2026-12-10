const env = process.env.ELEVENTY_ENV || 'production';
export default { env, analytics: env === 'production' };
