def pod_namespace(context, pod):
    """Returns the namespace a pod runs in."""
    found = shell.query(
        'kubectl --context "$context" get pods --all-namespaces --field-selector "metadata.name=$pod" -o jsonpath="{.items[0].metadata.namespace}"',
        vars = {"context": context, "pod": pod},
    )
    if not found.ok or not found.stdout.strip():
        fail("no pod named %s in %s" % (pod, context))
    return found.stdout.strip()
