<script lang="ts">
  let text = $state('');

  function handleSubmit(event: SubmitEvent) {
    event.preventDefault();
    if (!text.trim()) return;
    
    console.log('Submitted:', text);
    text = ''; // Clear input after submit
  }
</script>

<form class="input-group" onsubmit={handleSubmit}>
  <input 
    type="text" 
    bind:value={text} 
    placeholder="Enter URL address..." 
    aria-label="Text input"
  />
  <button type="submit">Monitor URL</button>
</form>

<style>
  .input-group {
    display: flex;
    align-items: stretch;
    gap: 8px; /* Space between input and button */
    max-width: 400px;
  }

  input {
    flex: 1; /* Allows the text box to fill remaining space */
    padding: 8px 12px;
    font-size: 1rem;
    border: 1px solid #ccc;
    border-radius: 6px;
  }

  button {
    padding: 8px 16px;
    font-size: 1rem;
    background-color: #ff3e00;
    color: white;
    border: none;
    border-radius: 6px;
    cursor: pointer;
  }

  button:hover {
    background-color: #d63600;
  }
</style>
