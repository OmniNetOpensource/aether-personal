# 本镜像固定沙箱与浏览器运行依赖；进程等 AgenticFS 挂载后按需分别启动，模板快照不携带用户配置或令牌。
FROM fc-e2b-registry.ap-southeast-1.cr.aliyuncs.com/runtime/desktop:v0.0.44
USER root
COPY --chmod=755 infra/sandbox/build.sh infra/sandbox/start.sh /opt/aether/
RUN /opt/aether/build.sh
ENV WORKSPACE=/mnt/workspace AIO_SANDBOX_HOME=/mnt/workspace AIO_DEFAULT_USER=user \
    AGENT_BROWSER_CONFIG=/opt/aether/agent-browser.json \
    AGENT_BROWSER_SKILLS_DIR=/opt/aether/agent-browser-skills
WORKDIR /mnt/workspace
